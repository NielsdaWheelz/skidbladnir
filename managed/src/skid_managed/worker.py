"""Run one managed coding conversation and bind caller actions to provider work."""

from __future__ import annotations

import argparse
import asyncio
import errno
import fcntl
import hashlib
import json
import os
import shutil
import signal
import socket
import sqlite3
import subprocess
import sys
import time
from collections import OrderedDict
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import AsyncExitStack, asynccontextmanager, suppress
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING, Any, Literal, NotRequired, Protocol, TypedDict
from uuid import UUID, uuid4, uuid5

from . import (
    _app_lifecycle,
    _goal_delivery,
    _idle_compaction,
    _plan_workspace,
    _prompt_edit,
    _prompt_suggestions,
    _pull_tools,
    _queue_edit,
    _reply_figures,
    _shell_blocks,
    _usage_recovery,
    _workspace_write,
    _worktrees,
)
from . import _provider_controls as native_controls
from ._action_forms import WORKFLOW_START_GRANTS, describe_action
from ._claude_diagnostics import SESSION_DIAGNOSTIC_STARTED, SESSION_DIAGNOSTICS
from ._claude_resume_dialog import ClaudeResumeDialogs
from ._context_transfer import valid_context_request
from ._conversations import ConversationBinding, find_conversation
from ._input_attachments import (
    CAPABILITY as _ATTACHMENTS_PROTOCOL,
)
from ._input_attachments import (
    CODEX_ROOT_QUESTION_STEER,
    FILE_TYPE,
    ComposedInput,
    Input,
    attachment_grant,
    attachment_sizes_fit,
    composed_digest,
    load_composed_input,
    request_files,
    valid_attachment_request,
)
from ._input_history import CAPABILITY as _INPUT_HISTORY_PROTOCOL
from ._input_history import TimedInput, read_admissions, read_history
from ._limits import _MAX_FINAL_TEXT_BYTES
from ._project_init import OPERATION as PROJECT_INIT
from ._prompt_text import (
    BRIEF_BYTES,
    PROMPT_RESPONSE_LIMIT,
    PROMPT_WORKER_WIRE_LIMIT,
    compact_instructions,
    composer_command,
    trim_prompt,
    valid_brief,
)
from ._protocol import EXECUTION_BACKEND as _EXECUTION_BACKEND
from ._protocol import PASSAGE_PROTOCOL as _PASSAGE_PROTOCOL
from ._protocol import SESSION_PROTOCOL as _SESSION_PROTOCOL
from ._question_files import attached_answer, prompt_files, retain_prompt_files
from ._requests import (
    Answered,
    Awaiting,
    MessageQuestion,
    RequestKind,
    Requests,
    decode,
    encode,
    request_name,
)
from ._review_items import bounded_page, visible_text
from ._review_view import ReviewView, SeekBusy, WindowExpired
from ._selection import Selection
from ._worker_review import EditorTooLarge, ReviewInputs, question_queue_digest, replace_file
from ._workflow_output import MAX_CHARS, WorkflowOutput, workflow_prompt
from .codex_app_server import CodexAppServerResponseError
from .errors import (
    AgentRuntimeDefect,
    AgentRuntimeError,
    IncompleteNativeAction,
    InvalidAgentRequest,
    LaunchRefused,
    NativeWriterExitUnconfirmed,
    ProtocolDefect,
    RecallNotSent,
    SessionMismatch,
    UnsupportedCapability,
)

if TYPE_CHECKING:
    from ._session_interaction import Interaction
    from ._worker_codex import CodexWorker

_SCROLL_PROTOCOL = "review-scroll/1"
_WIRE_BYTES = max(6 * MAX_CHARS + 2048, PROMPT_WORKER_WIRE_LIMIT)
type OutcomeState = Literal["answered", "failed", "interrupted", "unknown"]


PERMISSION_LEVELS = ("Supervised", "Auto-accept edits", "Auto", "Full access")
LAUNCH_ENVIRONMENT = (
    "SKID_MANAGED_SOCKET",
    "SKID_MANAGED_RESULTS",
    "SKID_MANAGED_PROVIDER",
    "SKID_RESUME_THREAD",
    "SKID_CHECKPOINT_RESTORE",
    "SKID_CHECKPOINT_CLAIM",
    "SKID_AUTOMATIC_TITLE",
    "SKID_RESTORE_ARCHIVE",
    "SKID_RETAINED_ACCOUNT",
    "SKID_LAUNCH_ID",
    "SKID_FORK_PARENT",
    "SKID_FORK_NATIVE",
    "SKID_FORK_TURN",
    "SKID_FORK_MODE",
    "SKID_SWITCH_APP",
    "SKID_MANAGED_ENVIRONMENT",
    "SKID_MANAGED_PROFILE",
    "SKID_MANAGED_NEW_THREAD_PERMISSION",
    "SKID_MANAGED_AUTO_COMPACT_WINDOW",
)


class Attention(TypedDict):
    kind: Literal["sign_in", "usage_limit", "work_failure"]
    reason: Literal[
        "credential_unavailable",
        "credential_rejected",
        "quota_exhausted",
        "rate_limited",
        "permission_denied",
        "provider_failed",
    ]
    resets_at: NotRequired[int]


class _PendingStatus(TypedDict):
    kind: Interaction
    id: str
    request_id: NotRequired[str]


class _WorkerStatus(TypedDict):
    state: Literal["idle", "working", "needs-input", "unavailable"]
    draft: bool
    interaction: NotRequired[Interaction]
    attention: NotRequired[Attention]
    pending_interaction: NotRequired[_PendingStatus]
    request: NotRequired[dict[str, str]]
    thread: NotRequired[str]
    epoch: NotRequired[str]
    session_protocol: NotRequired[str]
    execution_backend: NotRequired[str]
    selection: NotRequired[Selection]


@dataclass(frozen=True)
class Outcome:
    state: OutcomeState
    reason: str = ""
    answer: str = ""

    def __post_init__(self) -> None:
        try:
            size = len(self.answer.encode("utf-8"))
        except UnicodeError:
            size = -1
        reason = ""
        if size < 0 or "\0" in self.answer:
            reason = "invalid_final_answer"
        elif size > _MAX_FINAL_TEXT_BYTES:
            reason = "output_limit"
        elif self.state == "answered" and not self.answer.strip():
            reason = "no_final_answer"
        if reason:
            object.__setattr__(self, "answer", "")
            if self.state == "answered":
                object.__setattr__(self, "state", "failed")
                object.__setattr__(self, "reason", reason)


def _valid_composer_command(request: dict[str, Any]) -> bool:
    flags = request.keys() & {"compact_command", "goal_command"}
    if not flags:
        return True
    if len(flags) != 1 or request.get("scope") not in ("main", "note") or any(
        request.get(key) for key in (
            "sealed_input", "output_schema", "automatic", "attachments", "thread_references",
            "compact_before_send", "fresh_context",
        )
    ):
        return False
    text = request.get("brief")
    if not isinstance(text, str):
        return False
    if "compact_command" in flags:
        return request["compact_command"] is True and compact_instructions(text) is not None
    return request["goal_command"] is True and composer_command(text)[0] == "/goal"


def _valid_review_input(request: dict[str, Any], public_thread: str) -> bool:
    if request.keys() - {
        "op", "session_protocol", "action_id", "thread", "epoch", "digest", "mode",
        "brief", "observed_root", "editor_revision", "want_result", "fresh_context",
        "compact_before_send", "compact_command", "goal_command", "scope", "sealed_input",
        "attachments", "thread_references", "verified_thread_references", "source_segments", "source_offsets",
        "output_schema", "automatic", "home", "mcp_app_source", "message_question", "interactive", "author", "expected_workspace",
        "orchestration_mode", "orchestration_notice", "orchestration_task_return", "orchestration_provenance",
    }:
        return False
    if "expected_workspace" in request:
        cwd = request["expected_workspace"]
        if (not isinstance(cwd, str) or not os.path.isabs(cwd) or os.path.normpath(cwd) != cwd or "\x00" in cwd
            or len(os.fsencode(cwd)) > 4096 or request.get("mode") != "direct" or request.get("scope") != "note"
            or any(request.get(key) for key in ("sealed_input", "orchestration_mode", "automatic", "compact_command",
                                                "goal_command", "compact_before_send", "fresh_context"))):
            return False
    if "orchestration_provenance" in request:
        stamp = request["orchestration_provenance"]
        if not isinstance(stamp, dict) or stamp.keys() - {"input", "conversation", "sender"}:
            return False
        subject, saved = stamp.get("input"), stamp.get("conversation")
        if not isinstance(saved, dict) or saved.keys() != {"enrollment", "host", "conversation"}:
            return False
        address = saved["conversation"]
        if (not request.get("orchestration_mode") or not isinstance(address, dict)
            or address.get("thread") != public_thread or not isinstance(subject, dict)
            or subject.keys() != {"kind", "conversation", "key"} or subject["kind"] != "input"
            or subject["conversation"] != saved or not isinstance(subject["key"], dict)
            or subject["key"].keys() != {"storeIncarnation", "id"}
            or not _valid_uuid(subject["key"]["storeIncarnation"]) or subject["key"]["id"] != request.get("action_id")):
            return False
    if "orchestration_notice" in request and (
        request["orchestration_notice"] is not True or request.get("orchestration_mode") != "independent"
    ):
        return False
    if "orchestration_task_return" in request and (
        request["orchestration_task_return"] is not True or request.get("orchestration_notice") is not True
        or request.get("orchestration_mode") != "independent"
    ):
        return False
    if "orchestration_mode" in request:
        wants_result = request.get("orchestration_notice") is not True or request.get("orchestration_task_return") is True
        if (
            request.get("scope") != "note"
            or (request.get("want_result") is True) != wants_result
            or any(request.get(key) for key in (
                "automatic", "message_question", "sealed_input", "interactive", "fresh_context",
                "goal_command", "compact_command", "compact_before_send", "mcp_app_source",
            ))
        ):
            return False
        match request["orchestration_mode"]:
            case "independent":
                if request.get("mode") != "queue" or request.get("observed_root"):
                    return False
            case "steer":
                root = request.get("observed_root")
                if request.get("orchestration_notice") or request.get("mode") != "direct" or not isinstance(root, str) or not root:
                    return False
            case _:
                return False
    if "author" in request:
        author = request["author"]
        match author:
            case {"kind": "owner", "device": "desktop" | "phone"} | {"kind": "author", "device": "computer" | "phone"} if len(author) == 2:
                pass
            case {"kind": "author", "name": str(name)} if len(author) == 2 and name:
                pass
            case {"kind": "author", "name": str(name), "device": "computer"} if len(author) == 3 and name:
                pass
            case _:
                return False
    if "message_question" in request and (
        not _valid_uuid(request["message_question"]) or request.get("scope") != "note"
        or any(request.get(key) for key in (
            "automatic", "mcp_app_source", "sealed_input", "output_schema", "compact_before_send",
            "compact_command", "goal_command", "fresh_context", "thread_references",
        ))
    ):
        return False
    if "mcp_app_source" in request and (
        not _valid_digest(request["mcp_app_source"]) or request.get("mode") != "queue"
        or request.get("scope") != "note" or not request.get("home")
        or any(request.get(key) for key in ("compact_command", "goal_command", "fresh_context", "automatic",
                                             "attachments", "thread_references", "sealed_input", "compact_before_send", "output_schema"))
    ):
        return False
    mode = request.get("mode")
    scope = request.get("scope")
    automatic = request.get("automatic", "")
    if (
        request.get("session_protocol") != _SESSION_PROTOCOL
        or not isinstance(request.get("thread"), str)
        or not _valid_uuid(request.get("action_id", ""))
        or not _valid_uuid(request.get("epoch", ""))
        or not _valid_digest(request.get("digest"))
        or mode not in ("direct", "queue")
        or automatic not in ("", "schedule", "workflow", "worktree-continuation", "pull-request-watch")
        or not isinstance(request.get("want_result", False), bool)
        or not isinstance(request.get("fresh_context", False), bool)
    ):
        return False

    if "sealed_input" in request:
        if (
            "brief" in request or "attachments" in request or "thread_references" in request
            or request.get("fresh_context") or not valid_context_request(request)
        ):
            return False
    else:
        brief = request.get("brief", "")
        if scope not in ("main", "note") or not isinstance(brief, str):
            return False
        if "attachments" in request:
            if not valid_attachment_request(request):
                return False
            if trim_prompt(brief) and not valid_brief(brief, automatic):
                return False
        elif not valid_brief(brief, automatic):
            return False

    if "source_offsets" in request:
        offsets = request["source_offsets"]
        if not isinstance(offsets, list) or not offsets or automatic or "sealed_input" in request:
            return False
        end, size = 0, len(request["brief"].encode())
        for pair in offsets:
            if not isinstance(pair, list) or len(pair) != 2 or not all(type(value) is int for value in pair):
                return False
            start, following = pair
            if not end <= start < following <= size:
                return False
            end = following
    if "thread_references" in request or "verified_thread_references" in request:
        refs = request.get("thread_references")
        if (
            not isinstance(refs, list) or not 0 < len(refs) <= 64
            or not isinstance(request.get("verified_thread_references", []), list)
        ):
            return False
    if "output_schema" in request and not (
        isinstance(request["output_schema"], dict) and automatic == "workflow"
        and mode == "queue" and scope == "note" and request.get("want_result") is True
    ):
        return False
    if automatic == "worktree-continuation" and (
        mode != "queue" or scope != "note" or request.get("attachments") or request.get("thread_references")
    ):
        return False
    if "compact_before_send" in request and not (
        isinstance(request["compact_before_send"], str) and _valid_uuid(request["compact_before_send"])
        and scope in ("main", "note") and not request.get("fresh_context") and not request.get("observed_root")
        and not automatic and "sealed_input" not in request
    ):
        return False
    return _valid_composer_command(request)


class Provider(Protocol):
    permits: Callable[[str], bool]
    @property
    def session_title(self) -> str | None: ...
    @property
    def prompt_suggestion(self) -> tuple[str, str] | None: ...
    @property
    def attachment_provider(self) -> str: ...
    @property
    def attention(self) -> Attention | None: ...

    @property
    def can_steer(self) -> bool: ...

    @property
    def blocking_question(self) -> bool: ...

    @property
    def attachment_types(self) -> tuple[str, ...]: ...

    def validate_input(self, prompt: ComposedInput, operation: str, /) -> None: ...

    @property
    def connected(self) -> bool: ...
    def busy(self) -> bool: ...
    def input_blocked(self) -> bool: ...
    @property
    def thread_id(self) -> str: ...
    @property
    def review_workspace(self) -> str | None: ...
    @property
    def model(self) -> str: ...
    @property
    def root_id(self) -> str | None: ...
    async def capture_settings(self) -> dict[str, Any]: ...
    async def inventory_selection(self, budget_ms: int) -> Selection: ...
    async def unread_revision(self) -> str: ...
    async def fork_point(self) -> dict[str, object]: ...
    async def page(
        self, cursor: str, direction: str = "asc", *, work_id: str = ""
    ) -> dict[str, Any]: ...
    def live_blocks(self) -> list[dict[str, Any]]: ...
    async def run(
        self, text: Input, admitted: Callable[[str, str], None], action: str
    ) -> Outcome: ...
    async def prepare_restart(self) -> None: ...
    async def refresh_restart_catalog(self, executable: Path) -> None: ...
    async def retire_if_idle(self) -> bool: ...
    async def close_selected(self) -> bool: ...
    async def result_for_turn(self, root: str, /) -> Outcome: ...
    async def delivery_position(
        self, action: str, expected: ComposedInput | None = None, root_hint: str = "", /
    ) -> tuple[str, str] | None: ...
    async def delivery_status(
        self, action: str, root: str, expected: ComposedInput | None = None, /
    ) -> str | None: ...
    def work(self) -> list[dict[str, Any]]: ...
    def delegation_modes(self) -> dict[str, str] | None: ...

    def available_actions(self) -> list[dict[str, Any]]: ...
    def commands_catalog(self) -> list[dict[str, str]]: ...
    def qualification_settings(self) -> dict[str, object]: ...


type CloseState = Literal["pending", "closed", "refused", "unresolved"]


class CloseReceipt(TypedDict):
    id: str
    thread: str
    epoch: str
    state: CloseState
    reason: str


class Worker:
    def __init__(
        self,
        results: Path,
        *,
        requested_model: str = "",
        qualified_operations: frozenset[str] = frozenset(),
        additional_directories: tuple[str, ...] = (),
        interactive_only: bool = False,
        requests: Requests | None = None,
    ) -> None:
        from ._session_interaction import SessionInteraction

        self.outputs: WorkflowOutput | None = None
        self.results = results
        self.check_operations: Callable[[dict[str, object] | None], frozenset[str]] = (
            lambda _settings: qualified_operations
        )
        self.requested_model = requested_model
        self.additional_directories = additional_directories
        self.interactive_only = interactive_only
        self.checkout_record: Path | None = None
        self.pending_checkout_roots: set[str] = set()
        self.socket_name = ""
        self.claude_dialogs: ClaudeResumeDialogs | None = None
        self.input_history: Path | None = None
        self.input_account = ""
        self.session = SessionInteraction()
        self.provider: Provider
        self.turn: asyncio.Task[None] | None = None
        self.steering: asyncio.Task[None] | None = None
        self.inputs: ReviewInputs
        self.pending_work: dict[str, asyncio.Task[None]] = {}
        self.conversation: ConversationBinding
        self.binding_reads: dict[str, asyncio.Task[None]] = {}
        self.queue_task: asyncio.Task[None] | None = None
        self.session_changes: asyncio.Queue[tuple[str, str, asyncio.Future[None]]] = asyncio.Queue(1)
        self.rebinding = False
        self.parked = False
        self.queue_held_for_restart = False
        self.restart_target = ""
        self.review_changed: dict[str, asyncio.Event] = {}
        self.requests = requests
        self.closed = requests.stopping if requests is not None else asyncio.Event()
        self.requests_capability: Literal["requests/1"] | None = None
        self.retiring: str | None = None
        self.view = self.session.review_view
        self._composer_sequence = 0
        self.compaction_changed = asyncio.Event()
        self.compaction_changed.set()
        self.latest_native_run: tuple[str, str, str] | None = None
        self.suggestion_run = ""
        self.prompt_sample: asyncio.Task[None] | None = None
        self.title_sample: asyncio.Task[None] | None = None
        self._context_sample: _idle_compaction.ClaudeContextSample | None = None
        self._compacting_input = ""
        self.work_views: OrderedDict[str, ReviewView] = OrderedDict()

    @property
    def qualified_operations(self) -> frozenset[str]:
        return self.check_operations(self.provider.qualification_settings())

    def _native_run_changed(self, native: str, turn: str, phase: str) -> None:
        edge = native, turn, "completed" if phase == "answered" else phase
        if self.latest_native_run != edge:
            self.suggestion_run = ""
            if self.prompt_sample is not None:
                self.prompt_sample.cancel()
                self.prompt_sample = None
        self.latest_native_run = edge
        self._context_sample = None
        self.compaction_changed.set()

    def compaction_mode(self) -> _idle_compaction.ModeSetting:
        scope = self.conversation.scope
        return _idle_compaction.read_mode(
            self.results, self.conversation.environment, scope["profile"], scope["account"]
        )

    def _composer_compaction_available(self) -> bool:
        operation = "thread.compact" if self.provider.attachment_provider == "Codex" else "compact"
        return operation in self.qualified_operations

    def dismissed_resume_compaction(self) -> bool:
        history = self.conversation.history
        return bool(history and _app_lifecycle.dismissed_resume_compaction(history.db))

    def dismiss_resume_compaction(self) -> None:
        if history := self.conversation.history:
            _app_lifecycle.dismiss_resume_compaction(history.db)
            self.compaction_changed.set()

    async def claude_context_sample(self) -> _idle_compaction.ClaudeContextSample | None:
        from ._worker_claude import ClaudeWorker

        provider = self.provider
        if not isinstance(provider, ClaudeWorker):
            return None
        run = self.latest_native_run
        sample = await asyncio.to_thread(provider.history.latest_context, provider.context_request)
        if provider is not self.provider or run != self.latest_native_run:
            return None
        self._context_sample = sample
        return sample

    def compaction_idle(self, excluding: str = "", *, control_id: str = "") -> bool:
        from . import _claude_controls
        from ._worker_claude import ClaudeWorker

        provider, history = self.provider, self.conversation.history
        if not isinstance(provider, ClaudeWorker) or not history or not provider.connected:
            return False
        control = provider.claude_controls.compact
        if (
            self.closed.is_set() or self.retiring or not provider.permits("compact")
            or provider.commands.get("compact", {}).get("builtin") is not True
            or not _claude_controls._idle(provider) or self.steering
            or self.turn is not None and (not excluding or self._compacting_input != excluding)
            or provider.input_blocked() and (not control or control.input_id != control_id)
            or any(i != excluding for i, _ in self.inputs.queued())
            or history.native != provider.thread_id
        ):
            return False
        handoff = history.db.execute(
            "SELECT delivered,source FROM handoffs WHERE destination=? ORDER BY rowid DESC LIMIT 1",
            (history.session,),
        ).fetchone()
        return not handoff or handoff[0] == 1 or handoff[1] == history.session

    async def compact_sample(
        self, sample: _idle_compaction.ClaudeContextSample, action_id: str, *,
        before_expiry: bool = False, excluding: str = "",
    ) -> dict[str, Any]:
        async def check() -> None:
            current = await self.claude_context_sample()
            mode = self.compaction_mode().effective
            usable = current == sample and sample.thread == self.provider.thread_id
            if before_expiry:
                history = self.conversation.history
                usable = bool(
                    usable and mode == "beforeCacheExpires" and sample.kind == "message"
                    and sample.completed and sample.used_tokens >= _idle_compaction.MIN_TOKENS
                    and sample.cache_expires_at_ms
                    and time.time_ns() // 1_000_000 < sample.cache_expires_at_ms
                    and history and _app_lifecycle.status(history.db)["state"] == "active"
                    and not self.conversation.row.get("side")
                )
            else:
                usable = usable and mode != "off" and sample.stale() and not self.dismissed_resume_compaction()
            if not usable or not self.compaction_idle(excluding, control_id=action_id):
                raise UnsupportedCapability("Claude context changed", reason="compaction_context_changed")

        spec = f"{sample.thread}/{sample.turn}/{sample.item}/{'expiry' if before_expiry else 'return'}"
        request = {
            "op": "review-action", "action_id": action_id, "epoch": self.editor.epoch,
            "thread": sample.thread, "target_id": sample.thread, "operation": "compact",
            "digest": hashlib.sha256(spec.encode()).hexdigest(), "arguments": {},
        }
        return await self._review_action(request, before_compact_write=check)

    @property
    def can_receive(self) -> bool:
        return self.provider.connected or self.parked

    def reopen_settings(self, provider: Provider | None = None) -> dict[str, str]:
        effective = (provider if provider is not None else self.provider).qualification_settings()
        fields = (
            "model", "model_provider", "effort", "approval_policy", "sandbox", "permission_mode",
            "permission_profile", "permission_preset", "approvals_reviewer", "service_tier",
        )
        return {key: value for key in fields if isinstance(value := effective.get(key), str)}

    async def change_session(self, kind: str, action: str) -> None:
        if self.retiring:
            raise UnsupportedCapability("The session is already closing", reason="draining")
        ready = asyncio.get_running_loop().create_future()
        self.retiring = action
        try:
            self.session_changes.put_nowait((kind, action, ready))
            await ready
        finally:
            self.retiring = None

    def bind_provider(self, provider: Provider) -> None:
        if self.title_sample is not None:
            self.title_sample.cancel()
            self.title_sample = None
        self.provider = provider
        self.parked = False
        self.queue_held_for_restart = False
        self.restart_target = "session/" + str(uuid4())
        self.view.run_changed = self._native_run_changed
        self.latest_native_run = None
        self.suggestion_run = ""
        if self.prompt_sample is not None:
            self.prompt_sample.cancel()
            self.prompt_sample = None
        self._context_sample = None
        self.compaction_changed.set()
        provider.permits = lambda op: (
            self.provider is provider
            and self.inputs.data.get("closing", {}).get("state") not in ("pending", "closed", "unresolved")
            and (
                not self.retiring
                or op == "message.edit" and self.inputs.editing_prompt
                or (
                    op == "work.stop"
                    and self.inputs.entries.get(self.retiring, {}).get("operation") == "session.restart"
                )
                or op in ("session.retire", "request.answer")
                or op.startswith("request.answer.")
            )
            and op in self.qualified_operations
            and (op != "thread.recap.automatic" or not self.closed.is_set())
        )
        if hasattr(provider, "check_input_owner"):
            provider.check_input_owner = self._check_input_owner
        self.session.answers_enabled = provider.permits
        if self.claude_dialogs:
            self.claude_dialogs.ready.set()

    async def serve(self, path: Path, provider: Provider) -> None:
        self.bind_provider(provider)
        self.socket = path
        self.socket_name = path.name
        self.inputs = ReviewInputs(
            self.results / f"managed-{path.name}.json",
            self.conversation.public,
            self.closed.set,
            account=self.input_account,
            native_thread=provider.thread_id,
            keep_upload=lambda upload, files, parked: _prompt_edit.keep_editor_upload(self, upload, files, parked),
        )
        # A settled close belongs to the exited worker epoch, not to a reopened
        # visit that reads the same saved draft and input ledger.
        self.inputs.data.pop("closing", None)
        self.editor = self.inputs
        self.session.review_epoch = self.editor.epoch
        if self.conversation.switch and self.conversation.history:
            switch_id = self.conversation.launch_id
            draft = self.conversation.history.receive(switch_id)
            if self.inputs.data.get("received_switch") != switch_id:
                self.inputs.editor.update(
                    segments=draft.get("segments", []),
                    caret=draft.get("caret", 0),
                    threadReferences=draft.get("threadReferences", []),
                    restoredFiles=draft.get("restoredFiles", []),
                    revision=self.inputs.editor["revision"] + 1,
                )
                self.inputs.data["received_switch"] = switch_id
                self.inputs.save()
        if history := self.conversation.history:
            _prompt_edit.recover(self, history)
            await _prompt_edit.discard_stale(self, history)
            for action, entry in self.inputs.entries.items():
                if entry["state"] == "unknown" and entry["thread"] == self.conversation.public:
                    native = history.confirmed_mode(action, entry["digest"])
                    if native and entry.get("native_id", native) == native:
                        entry["native_id"] = native
                        self.inputs.settle(action, "applied")
            self.inputs.after_save = lambda: _app_lifecycle.queued_work(history.db, self.inputs)
            self.inputs.after_save()
            _app_lifecycle.restore(history.db, self)
        self.session.requests_changed = self._requests_changed
        self._requests_changed()
        self._wake_queue()
        self.session.bind_editor(self.editor)
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as listener:
            listener.bind(str(path))
            try:
                path.chmod(0o600)
                async with await asyncio.start_unix_server(
                    self.request, sock=listener, limit=_WIRE_BYTES
                ) as server:
                    for action, entry in self.inputs.entries.items():
                        if entry.get("attachment_input"):
                            self._track_result(action)
                    timer = None
                    if self.conversation.scope["provider"] == "claude":
                        from ._before_cache_expiry import compact_before_expiry

                        timer = asyncio.create_task(compact_before_expiry(self))
                    try:
                        await self.closed.wait()
                    finally:
                        self.closed.set()
                        server.close()
                        # Settle as ended before cancelling tasks that may withdraw their requests.
                        if self.requests is not None:
                            self.requests.end_binding()
                        all_tasks = [
                            *self.pending_work.values(),
                            *self.binding_reads.values(),
                        ]
                        if timer is not None:
                            all_tasks.append(timer)
                        if self.steering is not None:
                            all_tasks.append(self.steering)
                        if self.queue_task is not None:
                            all_tasks.append(self.queue_task)
                        if self.prompt_sample is not None:
                            all_tasks.append(self.prompt_sample)
                        if self.title_sample is not None:
                            all_tasks.append(self.title_sample)
                        if self.turn is not None:
                            all_tasks.append(self.turn)
                        for task in all_tasks:
                            task.cancel()
                        await asyncio.gather(*all_tasks, return_exceptions=True)
            finally:
                path.unlink(missing_ok=True)

    def _record(
        self, action: str, state: str, *, root: str = "", item: str = "", reason: str = ""
    ) -> None:
        entry = self.inputs.entries[action]
        if entry["state"] == "interrupted" and entry.get("reason") in (
            "cancelled_before_dispatch_by_archive", "cancelled_before_dispatch_by_delete"
        ):
            return

        if state in ("accepted", "steered") and root and item:
            if (edited := entry.get("question_effective_sha256")) and edited != entry["question_original_sha256"]:
                reason = "question_answer_edited"
            staged = entry.get("attachment_input", {})
            files = [(i, part["name"]) for i, part in prompt_files(staged)]
            if files:
                self.session.question_files.submitted(
                    entry.get("files_native", self.provider.thread_id), root, staged["thread"], action, "", files
                )
                if history := self.conversation.history:
                    history.sync_question_files()
            if self.provider.root_id == root:
                self.view.observe_run(self.provider.thread_id, root, "running")
            # Native maintenance has a result item but no model-authored user-message row.
            body = (
                ""
                if "compact_thread" in entry
                else entry.get("queue_text", entry.get("authored_text"))
            )
            history = self.conversation.history
            if (
                isinstance(body, str)
                and history is not None
                and history.admit(
                    action, root, item, body,
                    output_schema=entry.get("output_schema"),
                    orchestration_origin=entry.get("orchestration_provenance"),
                    author=entry.get("author"),
                    digest=entry["request_digest"],
                    app_context=entry.get("mcp_context"),
                    clear_app_context=bool(entry.get("fresh_context") and entry.get("automatic") != "schedule"),
                )
            ):
                authored = not entry.get("automatic") and "compact_thread" not in entry
                if self.conversation.note_user(body, authored=authored) and not self.provider.session_title:
                    from ._worker_codex import CodexWorker

                    if isinstance(self.provider, CodexWorker):
                        self.title_sample = asyncio.create_task(self._initial_title(self.provider, root))
                if not entry.get("queued"):
                    _app_lifecycle.sent(history.db, scheduled=entry.get("automatic") in ("schedule", "pull-request-watch"))
            if history and (switch := entry.get("portable_inline")):
                with history.db:
                    history.db.execute(
                        "UPDATE handoffs SET delivered=1 WHERE id=? AND destination=?",
                        (switch, history.session),
                    )
        if state == "accepted" and root and item and entry.get("operation") == "usage.resume":
            # A control receipt identifies the new native turn. Its authored item is in app history.
            entry["native_id"] = root
            state, root, item = "applied", "", ""
        # A bound Claude journal item already contains the verified inline bytes.
        # Codex uses a local path and can bind the item before materializing its rollout.
        if (state in ("accepted", "steered") and root and item) or state in ("refused", "interrupted"):
            entry.pop("mcp_context", None)
            entry.pop("mcp_payload_sha256", None)
        if state == "refused":
            self._discard_unsubmitted_files(entry)
            if entry.get("queue_model_receipt") and reason != "model_changed_before_send":
                reason = "model_changed_before_send/" + reason
        self.inputs.settle(
            action,
            state,
            root=root,
            item=item,
            reason=reason,
            attachments_consumed=bool(
                root
                and item
                and self.inputs.entries[action].get("attachment_input")
                and self.provider.attachment_provider == "Claude"
            ),
        )
        if self.inputs.entries[action].get("attachment_input"):
            self._track_result(action)
        if event := self.review_changed.get(action):
            event.set()
        self.compaction_changed.set()

    async def _initial_title(self, provider: CodexWorker, root: str) -> None:
        # The native TUI requests its own title. An app-server client owns this request.
        def eligible() -> bool:
            row = self.conversation.row
            history = self.conversation.history
            if (
                self.provider is not provider or self.retiring or self.parked or self.closed.is_set()
                or row["native"] != provider.thread_id or row.get("initialTitle") != ""
                or provider.session_title or history is None
            ):
                return False
            state = _app_lifecycle.status(history.db, row)
            return not state.get("title") and state["state"] not in ("archived", "deleted")

        try:
            if not eligible():
                return
            result = await provider.client.request(
                "thread/sample",
                {
                    "threadId": provider.thread_id, "expectedTurnId": root,
                    "allowInProgressTurn": True, "disableMcp": True, "threadSource": "thread_title",
                    "prompt": "Give the user's task a short, concrete conversation title. Return only the title on one line.",
                },
                timeout_seconds=35,
            )
            if not isinstance(result, dict) or result.get("sourceTurnId") != root:
                return
            title = result.get("text")
            if (
                isinstance(title, str) and (title := title.strip())
                and len(title) <= 120 and title.isprintable() and eligible()
            ):
                self.conversation.save_initial_title(title)
        except (AgentRuntimeError, AgentRuntimeDefect, CodexAppServerResponseError, OSError, sqlite3.Error):
            # Naming is best effort. The first user admission has already committed.
            pass

    def _unbound_queue(self) -> str | None:
        return next(
            (
                action
                for action, entry in self.inputs.entries.items()
                if entry.get("queued")
                and not (entry.get("goal_clear") or entry.get("goal_control"))
                and entry["state"] == "unknown"
                and not entry.get("accepted_item")
            ),
            None,
        )

    def _wake_queue(self) -> None:
        self.compaction_changed.set()
        if self.queue_task is None and "queue" in self.qualified_operations:
            self.queue_task = asyncio.create_task(self._dispatch_queue())

    def _attachment_types(self) -> dict[str, list[str]]:
        if (
            not self.can_receive
            or self.closed.is_set()
            or self.retiring
            or self.provider.input_blocked()
        ):
            return {}
        grants = self.qualified_operations
        question = self.provider.blocking_question
        steer_operation = CODEX_ROOT_QUESTION_STEER if question else "steer"
        offers = {}
        for op in ("send", "steer", "queue"):
            if op not in grants or question and not (op == "queue" or op == "steer" and self.provider.can_steer):
                continue
            media_types = [
                media for media in self.provider.attachment_types
                if attachment_grant(steer_operation if op == "steer" else op, media) in grants
                and (op != "send" or self.provider.attachment_provider != "Codex"
                     or "steer" in grants and attachment_grant("steer", media) in grants)
            ]
            if self.provider.attachment_provider != "Antigravity" and (not question or op == "queue"):
                media_types.append(FILE_TYPE)
            if media_types:
                offers[op] = media_types
        return offers

    async def _load_attachments(self, request: dict[str, Any]) -> ComposedInput:
        # Upload manifests name the app thread. The current adapter receives its native id.
        if request["thread"] not in (self.conversation.public, self.provider.thread_id):
            raise ValueError("attachment conversation changed")
        return await asyncio.to_thread(
            load_composed_input,
            self.results,
            {**request, "thread": self.conversation.public},
            self.socket_name,
            self.provider.attachment_provider,
        )

    def _owns_message_question(self, group: str) -> bool:
        history = self.conversation.history
        return bool(
            history and history.native == self.provider.thread_id and history.thread == self.conversation.public
            and history.pending_questions(group)
        )

    def _dispatch_scope(self) -> dict[str, Any] | None:
        modes = self.provider.delegation_modes()
        if self.interactive_only or not modes or not self.input_account:
            return None
        policy = self.provider.qualification_settings()
        if self.provider.attachment_provider == "Claude" and not policy.get("queue_permission_policy"):
            return None
        if self.provider.attachment_provider == "Codex" and not (
            policy.get("approval_policy") and policy.get("sandbox")
        ):
            return None
        return {
            **self.conversation.scope,
            "public": self.conversation.public, "native": self.provider.thread_id,
            "input_account": self.input_account, "directories": list(self.additional_directories), "modes": modes,
            "policy": {key: policy[key] for key in (
                "sandbox", "approval_policy", "approvals_reviewer", "permission_profile",
                "permission_preset", "permission_mode", "permission_before_plan", "queue_permission_policy",
            ) if key in policy},
        }

    def _check_input_owner(self, action: str, operation: str | None) -> None:
        entry = self.inputs.entries.get(action, {})
        if (cwd := entry.get("expected_workspace")) is not None and (
            self.provider.review_workspace != cwd or self.editor.epoch != entry["epoch"]
        ):
            raise UnsupportedCapability("The selected workspace changed", reason="workspace_changed")
        if operation is None:
            return
        if entry.get("orchestration_mode") and (self.retiring or self.closed.is_set()):
            raise UnsupportedCapability("The selected session is closing", reason="session_closing")
        if entry.get("orchestration_mode") and (
            entry["state"] != "claimed" or entry.get("dispatch_epoch") != self.editor.epoch
            or entry.get("dispatch_scope") != self._dispatch_scope()
            or (operation == "steer" and self.provider.root_id != entry.get("steer_root"))
        ):
            raise UnsupportedCapability("The claimed orchestration destination changed", reason="dispatch_scope_changed")
        if not (group := entry.get("message_question")):
            return
        if self.retiring or self.closed.is_set() or not self._owns_message_question(group):
            raise UnsupportedCapability("The original question is no longer open", reason="message_question_closed")
        if operation != "queue" and (
            (self.provider.root_id or "") != entry.get("steer_root", "")
            or not self.provider.can_steer or self.provider.input_blocked()
            or operation not in self.qualified_operations
            or operation == "send" and ("steer" not in self.qualified_operations
                                        or any(other.get("fresh_context") for _, other in self.inputs.queued()))
            or any(p["mediaType"] not in self._attachment_types().get(operation, ())
                   for p in entry.get("attachment_input", {}).get("attachments", ()))
        ):
            raise UnsupportedCapability("The direct question route changed before send", reason="message_question_needs_queue")

    def _queue_message_question(self, action: str, text: Input) -> None:
        # Called only before the first native write. Keep the original action and its sealed input.
        entry = self.inputs.entries[action]
        if not self._owns_message_question(entry["message_question"]):
            self._record(action, "refused", reason="message_question_closed")
            return
        if reason := self._review_controls()["unavailable_modes"].get("queue"):
            self._record(action, "refused", reason=reason)
            return
        if isinstance(text, ComposedInput) and (staged := entry.get("attachment_input")):
            types = self._attachment_types().get("queue", ())
            if any(p["mediaType"] not in types for p in staged["attachments"]):
                self._record(action, "refused", reason="attachment_type_unavailable")
                return
            try:
                self.provider.validate_input(text, "queue")
            except InvalidAgentRequest:
                self._record(action, "refused", reason="attachment_input_limit")
                return
        self._discard_unsubmitted_files(entry)
        for key in ("start_dispatched", "steer_root", "mcp_context", "mcp_payload_sha256"):
            entry.pop(key, None)
        entry.setdefault("queue_text", entry["authored_text"])
        self.inputs.admit_queue(action, text)
        if history := self.conversation.history:
            _app_lifecycle.sent(history.db, scheduled=False)
        if event := self.review_changed.get(action):
            event.set()
        self._wake_queue()

    def open_requests(self) -> list[tuple[str, RequestKind, bool]]:
        # Delete the legacy arm once all adapters raise through Requests.
        root = self.provider.root_id
        legacy = [
            (prompt.request_id or prompt.id, prompt.kind, bool(prompt.work_id and prompt.work_id != root))
            for prompt in self.session.prompts if not prompt.answer.done()
        ]
        if self.requests is not None:
            legacy.extend(
                (request.handle, request.kind, bool(request.requester.work)) for request in self.requests.pending()
            )
        return legacy

    def _requests_changed(self) -> None:
        self.compaction_changed.set()
        # The first provider can raise before serve has bound it to the worker.
        if self.socket_name and (history := self.conversation.history):
            _app_lifecycle.prompts(history.db, self.open_requests())

    def _request_sent(self, owner: tuple[str, str], answered: Answered) -> None:
        native, turn = owner
        files = (file.attachment.name for field in answered.files.values() for file in field)
        self.session.question_files.submitted(
            native, turn, self.conversation.public, answered.answer.action, answered.request.handle, enumerate(files),
        )
        if history := self.conversation.history:
            history.sync_question_files()

    def _queue_waiting(self, entry: dict[str, Any]) -> bool:
        if (
            self.retiring or self.turn or self.steering or self.provider.busy()
            or self.provider.input_blocked() or entry.get("stopping_goal_turn")
        ):
            return True
        if not entry.get("fresh_context"):
            return False
        if (
            self.open_requests()
            or self.pending_work
            or self.binding_reads
        ):
            return True
        if any(
            other.get("start_dispatched")
            and not other.get("accepted_item")
            and other["state"] in ("claimed", "accepted", "unknown")
            for other in self.inputs.entries.values()
        ):
            return True
        return self.session_background_work()

    def _queue_paused(self, entry: dict[str, Any]) -> bool:
        return bool(self.inputs.data.get("queue_paused") or entry.get("restart_paused") or (
            self.queue_held_for_restart and entry.get("orchestration_mode") != "independent"
        ))

    async def _dispatch_queue(self) -> None:
        try:
            while not self.closed.is_set() and self.can_receive:
                if self.inputs.data.get("queue_paused"):
                    return
                # An unbound native delivery might still take the next turn.
                if uncertain := self._unbound_queue():
                    await self._observe_binding(uncertain)
                    if self._unbound_queue():
                        return
                pending = [
                    (key, row) for key, row in self.inputs.queued() if row["state"] == "queued"
                ]
                if not pending:
                    return
                action, entry = pending[0]
                if self._queue_paused(entry):
                    return
                if self._queue_waiting(entry):
                    # Provider-initiated turns can finish while every client is detached.
                    await asyncio.sleep(0.2)
                    continue
                if entry.get("goal_clear"):
                    await _goal_delivery.apply(self, action, entry)
                    continue
                if control := entry.get("goal_control"):
                    if (entry["thread"] != self.conversation.public or control["thread"] != self.provider.thread_id
                        or entry.get("input_account") != self.input_account):
                        self._record(action, "refused", reason="target_changed")
                        continue
                    self.inputs.settle(action, "claimed")
                    await self._apply_review_action({
                        **control, "action_id": action, "epoch": self.editor.epoch, "goal_command": True,
                    }, entry)
                    if entry["state"] == "unknown":
                        self.inputs.data["queue_paused"] = True
                        self.inputs.save()
                    continue
                digest = entry["payload_sha256"]
                revision = _queue_edit.revision(entry)
                if entry["thread"] != self.conversation.public:
                    self._record(action, "refused", reason="target_changed")
                    continue
                if staged := entry.get("attachment_input"):
                    try:
                        text = await self._load_attachments(staged)
                        if composed_digest(text) != digest:
                            raise ValueError("queued input changed")
                        self.provider.validate_input(text, "queue")
                    except (OSError, ValueError, InvalidAgentRequest):
                        if entry["state"] == "queued" and _queue_edit.revision(entry) == revision:
                            self._record(action, "refused", reason="sealed_attachments_invalid")
                        continue
                else:
                    text = entry["payload"]
                if (
                    entry["state"] == "queued"
                    and _queue_edit.revision(entry) == revision
                    and not self._queue_paused(entry)
                    and not self._queue_waiting(entry)
                ):
                    if entry.get("orchestration_mode") == "independent" and not self.inputs.claim_queued(
                        action, self._dispatch_scope()
                    ):
                        continue
                    self.turn = asyncio.create_task(self._turn(text, action, queued=True), name=action)
                    await self.turn
        finally:
            self.queue_task = None

    def _retirement_blocker(
        self, action: str = "", *, allow_sealed_results: bool = False, interactive: bool = False,
    ) -> str:
        if not action and self.interactive_only and not interactive:
            return "account_unverified"
        if not action and "session.retire" not in self.qualified_operations:
            return "native_drain_unverified"
        if (
            self.provider.busy()
            or self.turn
            or self.steering
            or self.open_requests()
            or self.pending_work
            or self.editor.editor.get("pending")
        ):
            return "work_pending"
        for ident, entry in self.inputs.entries.items():
            if ident == action:
                continue
            if entry["state"] in ("claimed", "queued", "unknown"):
                return "unsettled_input"
            if entry.get("want_result") and entry["state"] in ("accepted", "steered"):
                path = self.results / f"review-{ident}.result"
                if not path.is_file():
                    return "result_pending"
                if not allow_sealed_results and path.stat().st_size:
                    return "unacknowledged_result"
        return ""

    async def _retire(self, ident: str, thread: str, epoch: str, *, interactive: bool) -> dict[str, str]:
        if thread != self.provider.thread_id or epoch != self.editor.epoch:
            return {"state": "blocked", "reason": "target_changed"}
        attempts = self.inputs.data.setdefault("retirements", {})
        if previous := attempts.get(ident):
            if previous["epoch"] != epoch or previous["thread"] != self.conversation.public:
                return {"state": "blocked", "reason": "target_changed"}
            return previous
        if self.retiring:
            return {"state": "blocked", "reason": "draining"}
        if reason := self._retirement_blocker(
            allow_sealed_results=not self.interactive_only, interactive=interactive,
        ):
            return {"state": "blocked", "reason": reason}
        receipt = {
            "id": ident,
            "thread": self.conversation.public,
            "epoch": epoch,
            "state": "draining",
        }
        marker = self.results / f"managed-{self.socket_name}.retired.json"
        attempts[ident] = receipt
        self.inputs.save()
        replace_file(marker, json.dumps(receipt).encode())
        self.retiring = ident
        try:
            drained = await self.provider.retire_if_idle()
        except (
            AgentRuntimeError,
            AgentRuntimeDefect,
            CodexAppServerResponseError,
            OSError,
            TimeoutError,
        ):
            receipt["state"] = "unknown"
        else:
            receipt["state"] = "retired" if drained else "blocked"
        self.inputs.save()
        replace_file(marker, json.dumps(receipt).encode())
        if receipt["state"] == "blocked":
            self.retiring = None
        return receipt

    async def _close_selected(
        self, ident: str, thread: str, epoch: str, *, observe: bool,
    ) -> CloseReceipt:
        def receipt(state: CloseState, reason: str = "") -> CloseReceipt:
            return CloseReceipt(
                id=ident, thread=self.conversation.public, epoch=epoch, state=state, reason=reason
            )

        if thread != self.conversation.public or epoch != self.editor.epoch:
            return receipt("refused", "target_changed")
        path = self.results / f"managed-{self.socket_name}.close-{ident}.json"
        try:
            return json.loads(path.read_bytes())
        except FileNotFoundError:
            pass
        if (active := self.inputs.data.get("closing")) and active.get("id") == ident:
            return active
        # The worker event loop, under its generation lease, writes one vote
        # before yielding. An observation can revoke a queued but unseen PUT.
        if observe or self.retiring or self.rebinding or self.closed.is_set():
            reason = "close_revoked_before_effect" if observe else "provider_rebinding" if self.rebinding else "draining"
            result = receipt("refused", reason)
            replace_file(path, json.dumps(result).encode())
            return result
        self.inputs.data["closing"] = receipt("pending")
        self.inputs.save()
        self.retiring = ident
        try:
            # Parked is published only after the owned provider context has exited.
            closed = self.parked or await self.provider.close_selected()
            if closed:
                for action, entry in self.inputs.entries.items():
                    if entry["state"] not in ("claimed", "queued"):
                        continue
                    sent = any(entry.get(field) for field in (
                        "accepted_item", "start_dispatched", "steer_root", "goal_dispatched",
                    ))
                    if sent or not entry.get("input_mode"):
                        self.inputs.settle(action, "unknown", reason="close_interrupted_delivery")
                    else:
                        self.inputs.settle(action, "refused", reason="cancelled_before_dispatch_by_close")
        except (AgentRuntimeError, AgentRuntimeDefect, CodexAppServerResponseError, OSError, TimeoutError):
            result = receipt("unresolved", "writer_exit_unconfirmed")
        else:
            result = receipt("closed") if closed else receipt("refused", "provider_refused")
        replace_file(path, json.dumps(result).encode())
        self.inputs.data["closing"] = result
        if result["state"] == "refused":
            self.retiring = None
        elif result["state"] == "closed":
            self.closed.set()
        return result

    def _prepare_prompt_files(self, action: str) -> bool:
        entry = self.inputs.entries[action]
        staged = entry.get("attachment_input", {})
        if any(prompt_files(staged)):
            try:
                entry["files_native"] = self.provider.thread_id
                self.session.question_files.prepare(entry["files_native"], staged["thread"], action)
                retain_prompt_files(self.results, self.socket_name, staged)
            except (ValueError, OSError):
                self._record(action, "refused", reason="sealed_attachments_invalid")
                return False
        return True

    def _discard_unsubmitted_files(self, entry: dict[str, Any]) -> None:
        staged = entry.get("attachment_input", {})
        if not entry.get("accepted_item") and any(prompt_files(staged)):
            self.session.question_files.abandon(staged["thread"], staged["action_id"])

    def _track_result(self, action: str) -> None:
        entry = self.inputs.entries[action]
        if (
            entry["state"] in ("accepted", "steered")
            and entry.get("accepted_item")
            and (root := entry.get("actual_root"))
            and action not in self.pending_work
            and (
                entry.get("attachment_input")
                or entry.get("want_result")
                and not (self.results / f"review-{action}.result").exists()
            )
        ):
            self.pending_work[action] = asyncio.create_task(self._return_result(action, root))

    async def _return_result(self, action: str, root: str) -> None:
        try:
            # Compaction admits only after the exact native boundary completes. An empty
            # assistant answer from a replay of that maintenance turn is immaterial.
            outcome = (
                Outcome("answered", answer="conversation compacted")
                if "compact_thread" in self.inputs.entries[action]
                else await self.provider.result_for_turn(root)
            )
            self._finish_result(action, root, outcome)
        except (
            AgentRuntimeError,
            AgentRuntimeDefect,
            CodexAppServerResponseError,
            OSError,
            TimeoutError,
        ):
            # A later observation may recover the same turn after reconnect.
            pass
        finally:
            self.pending_work.pop(action, None)

    def _finish_result(self, action: str, root: str, outcome: Outcome) -> None:
        if outcome.state == "unknown":
            return
        self.inputs.finish_attachments(action, root)
        entry = self.inputs.entries[action]
        if (
            outcome.state == "answered"
            and not any(key in entry for key in ("operation", "compact_thread", "goal_control"))
            and self.latest_native_run == (self.provider.thread_id, root, "completed")
            and self.suggestion_run != root and _prompt_suggestions.enabled(self.results, self.conversation.public)
        ):
            self.suggestion_run = root
            from ._worker_codex import CodexWorker

            if isinstance(self.provider, CodexWorker):
                self.prompt_sample = asyncio.create_task(_prompt_suggestions.sample_codex(self, self.provider, root))
        if "output_schema" in entry and (history := self.conversation.history):
            ending = (
                "completed"
                if outcome.state == "answered" or outcome.reason == "no_final_answer"
                else outcome.state
            )
            with history.db:
                history.db.execute("UPDATE workflow_outputs SET ending=? WHERE action=?", (ending, action))
        if entry.get("want_result"):
            path = self.results / f"review-{action}.result"
            if not path.exists():
                _seal(path, outcome, entry)

    def _model_context(self, action: str, prompt: Input, *, operation: str) -> Input:
        from . import _mcp_app_context

        entry = self.inputs.entries[action]
        history = self.conversation.history
        if (
            history is None or history.native != self.provider.thread_id or "authored_text" not in entry
            or entry.get("automatic") or entry.get("fresh_context") or self.provider.blocking_question
            or history.provider == "claude" and entry.get("queue_text", entry["authored_text"]).lstrip().startswith("/")
        ):
            return prompt
        native_context = operation in ("start", "steer") and history.provider == "codex"
        _mcp_app_context.freeze(
            history, entry, separate=native_context, all_notes=history.provider == "codex" and operation != "steer"
        )
        if offer := entry.get("mcp_context"):
            if offer["session"] != history.session:
                raise UnsupportedCapability("The app context visit changed", reason="target_changed")
            offer.setdefault("base_text", prompt if isinstance(prompt, str) else prompt.text)
            prompt = _mcp_app_context.project(prompt, offer)
            entry["mcp_payload_sha256"] = composed_digest(prompt)
            self.inputs.save()
        return prompt

    def _steer_refusal(self) -> str:
        if not self.provider.can_steer:
            return "dialog" if self.open_requests() else "busy"
        return ""

    async def _review_steer(self, text: Input, action: str, expected_root: str) -> None:
        original_text = text
        try:
            entry = self.inputs.entries[action]
            exact = entry.get("orchestration_mode") == "steer"
            if exact and not isinstance(self.provider, native_controls.ExactSteering):
                self._record(action, "refused", reason="exact_steer_unavailable")
                return
            if entry.get("message_question") and (
                self.provider.root_id != expected_root or not self.provider.can_steer or "steer" not in self.qualified_operations
            ):
                self._queue_message_question(action, text)
                return
            if self.retiring or "steer" not in self.qualified_operations:
                self._record(action, "refused", reason="control_unavailable")
                return
            if self.provider.root_id != expected_root:
                self._record(action, "refused", reason="turn_changed")
                return
            if reason := self._steer_refusal():
                self._record(action, "refused", reason=reason)
                return
            if not self.provider.connected:
                self._record(action, "refused", reason="target_changed")
                return
            if not self._prepare_prompt_files(action):
                return
            if not await _queue_edit.select_model(self, action):
                return
            reason = "turn_changed" if self.provider.root_id != expected_root else self._steer_refusal()
            if reason:
                if entry.get("message_question"):
                    self._queue_message_question(action, text)
                else:
                    self._record(action, "refused", reason=reason)
                return
            # Record the attempted boundary before the provider can take or move the input.
            if exact:
                if entry.get("epoch") != self.editor.epoch or entry.get("dispatch_scope") != self._dispatch_scope():
                    self._record(action, "refused", reason="dispatch_scope_changed")
                    return
                entry["dispatch_epoch"] = self.editor.epoch
            entry["steer_root"] = expected_root
            self.inputs.save()
            text = self._model_context(action, text, operation="steer")
            if exact:
                accepted = await native_controls.require(self.provider, native_controls.ExactSteering).steer_exact(
                    text, action, expected_root
                )
            else:
                accepted = await native_controls.require(self.provider, native_controls.Steering).steer(text, action)
            if accepted is None:
                self._record(action, "refused", reason="turn_ended")
            else:
                root, item = accepted
                if not root or not item or (exact and root != expected_root):
                    self._record(action, "unknown")
                    return
                state = (
                    "steered"
                    if root == expected_root
                    else await self.provider.delivery_status(
                        action, root, text if isinstance(text, ComposedInput) else None
                    )
                )
                if state not in ("steered", "accepted"):
                    self._record(action, "unknown", reason="outcome_unconfirmed")
                    return
                self._record(
                    action,
                    state,
                    root=root,
                    item=item,
                    reason="" if root == expected_root else "next_turn",
                )
                self._track_result(action)
        except UnsupportedCapability as error:
            if error.reason == "message_question_needs_queue":
                self._queue_message_question(action, original_text)
            else:
                self._record(action, "refused", reason=error.reason)
        except Exception:
            self._record(action, "unknown", reason="outcome_unconfirmed")
            if not self.provider.connected:
                self.closed.set()
        finally:
            self.steering = None

    async def _queue_action(self, request: dict[str, Any]) -> None:
        action, target = request["action_id"], request.get("target_id", "")
        operation, args = request["operation"], request.get("arguments", {})
        original = self.inputs.entries.get(target, {})
        can_change = (not self.turn or self.turn.get_name() != target) and original.get("state") == "queued" and (
            operation == "queue.remove" or not (original.get("goal_clear") or original.get("goal_control"))
        )
        if operation != "queue.edit" and args:
            self.inputs.settle(action, "invalid", reason="invalid_arguments")
            return
        if operation in ("queue.pause", "queue.resume"):
            if target != self.provider.thread_id:
                self.inputs.settle(action, "refused", reason="target_changed")
                return
            self.queue_held_for_restart = False
            self.inputs.data["queue_paused"] = operation == "queue.pause"
            if operation == "queue.resume":
                for _, pending in self.inputs.queued():
                    pending.pop("restart_paused", None)
        elif original.get("orchestration_mode") and operation in ("queue.edit", "queue.send_now"):
            self.inputs.settle(action, "refused", reason="input_intent_frozen")
            return
        elif operation == "queue.edit":
            if not await _queue_edit.apply(self, request, original):
                return
            if original.get("message_question"):
                original["question_effective_sha256"] = question_queue_digest(original)
        elif not can_change:
            self.inputs.settle(action, "refused", reason="queue_changed")
            return
        elif operation == "queue.remove":
            # Commit withdrawal and the control receipt together.
            self.inputs.entries[action].update(state="applied", native_id="skid-queue/" + target)
            self.inputs.settle(target, "interrupted", reason="queue_removed")
            return
        else:
            root = self.provider.root_id or ""
            mode = "steer" if root else "send"
            if (
                mode not in self.qualified_operations
                or root
                and ("compact_thread" in original or original.get("fresh_context"))
                or self.provider.input_blocked()
                or self.steering
                or (root and not self.provider.can_steer)
                or (not root and (self.turn or self.provider.busy()))
            ):
                self.inputs.settle(action, "refused", reason="control_unavailable")
                return
            digest = original["payload_sha256"]
            revision = _queue_edit.revision(original)
            if staged := original.get("attachment_input"):
                try:
                    prompt = await self._load_attachments(staged)
                    if composed_digest(prompt) != digest:
                        raise ValueError("queued input changed")
                    self.provider.validate_input(prompt, mode)
                except (OSError, ValueError, InvalidAgentRequest):
                    self.inputs.settle(action, "refused", reason="sealed_attachments_invalid")
                    return
            else:
                prompt = original["payload"]
            if (
                original["state"] != "queued"
                or _queue_edit.revision(original) != revision
                or (self.provider.root_id or "") != root
                or self.steering
                or self.provider.input_blocked()
                or (root and not self.provider.can_steer)
                or (not root and (self.turn or self.provider.busy()))
            ):
                self.inputs.settle(action, "refused", reason="queue_changed")
                return
            original.update(state="claimed", sent_now=True)
            if root:
                self.steering = asyncio.create_task(self._review_steer(prompt, target, root))
            else:
                self.turn = asyncio.create_task(self._turn(prompt, target))
        self.inputs.entries[action]["native_id"] = "skid-queue/" + target
        self.inputs.settle(action, "applied")
        self._wake_queue()

    def _recall_target(self) -> str:
        pending = self.inputs.queued()
        if not pending:
            return ""
        ident, entry = pending[-1]
        if entry.get("goal_clear") or entry.get("goal_control") or entry.get("recalling") or (
            entry["state"] != "queued" and "queue.recall" not in self.qualified_operations
        ):
            return ""
        return ident

    async def _recall_queue(self, request: dict[str, Any]) -> None:
        action, target = request["action_id"], request.get("target_id", "")
        if request.get("arguments"):
            self.inputs.settle(action, "invalid", reason="invalid_arguments")
            return
        if not target or target != self._recall_target():
            self.inputs.settle(action, "refused", reason="queue_changed")
            return
        note = self.inputs.queued_note(target)
        if not note and self.inputs.draft_occupied():
            self.inputs.settle(action, "refused", reason="draft_occupied")
            return
        original = self.inputs.entries[target]
        revision = self.inputs.editor["revision"]
        if original["state"] == "queued":
            witness = "skid-queue/" + target
        else:
            try:
                staged = original.get("attachment_input")
                expected = await self._load_attachments(staged) if staged else None
            except (OSError, ValueError):
                self.inputs.settle(action, "refused", reason="sealed_attachments_invalid")
                return
            if not note and (
                self.inputs.draft_occupied() or revision != self.inputs.editor["revision"]
            ):
                self.inputs.settle(action, "refused", reason="draft_changed")
                return
            if target != self._recall_target():
                self.inputs.settle(action, "refused", reason="queue_changed")
                return
            original["recalling"] = action
            self.inputs.save()
            try:
                if expected is not None and (offer := original.get("mcp_context")):
                    from ._mcp_app_context import project

                    expected = project(expected, offer)
                witness = await native_controls.require(self.provider, native_controls.NativeQueue).recall_queued(
                    target, original.get("mcp_payload_sha256") or original["payload_sha256"], expected
                )
            except (RecallNotSent, UnsupportedCapability) as error:
                reason = error.code if isinstance(error, RecallNotSent) else "control_unavailable"
                original.pop("recalling", None)
                self.inputs.settle(action, "refused", reason=reason)
                return
            except Exception:
                if original["state"] in ("claimed", "unknown") and not original.get(
                    "accepted_item"
                ):
                    original.update(state="unknown", reason="recall_unconfirmed")
                self.inputs.settle(action, "unknown", reason="outcome_unconfirmed")
                return
            if not witness:
                original.pop("recalling", None)
                self.inputs.settle(action, "refused", reason="queue_changed")
                return
            if original.get("accepted_item"):
                self.inputs.settle(action, "unknown", reason="outcome_unconfirmed")
                return
        self._discard_unsubmitted_files(original)
        self.inputs.recall(action, target, revision, witness, note=note)

    def _status_fields(self) -> _WorkerStatus:
        requests = self.requests.pending() if self.requests is not None else ()
        state: Literal["idle", "working", "needs-input", "unavailable"] = (
            "needs-input"
            if requests
            else "unavailable"
            if not self.can_receive
            else "needs-input"
            if self.requests_capability is None and self.session.pending_prompt is not None
            else "working"
            if self.turn is not None or self.steering or self.provider.busy()
            else "idle"
        )
        status: _WorkerStatus = {
            "state": state,
            "draft": self.session.draft,
            **({"attention": attention} if self.provider.connected and (attention := self.provider.attention) else {}),
        }
        if requests:
            oldest = requests[0]
            status.update(thread=self.provider.thread_id, request={
                "handle": oldest.handle,
                "kind": oldest.kind,
                "summary": request_name(oldest.display.summary),
                "requester": oldest.requester.label,
            })
        return status

    async def _inventory_status(self, budget_ms: int) -> _WorkerStatus:
        provider, thread, epoch = self.provider, self.conversation.public, self.editor.epoch
        selection: Selection = {}
        if provider.connected and not self.retiring and not self.closed.is_set():
            selection = await provider.inventory_selection(budget_ms)
        if (
            self.provider is not provider or self.conversation.public != thread or self.editor.epoch != epoch
            or not provider.connected or self.retiring or self.closed.is_set()
        ):
            selection = {}
        return {
            **self._status(),
            "thread": self.conversation.public,
            "epoch": self.editor.epoch,
            "session_protocol": _SESSION_PROTOCOL,
            "execution_backend": _EXECUTION_BACKEND,
            "selection": selection,
        }

    def _status(self) -> _WorkerStatus:
        status = self._status_fields()
        if self.requests_capability is None and (prompt := self.session.pending_prompt):
            pending: _PendingStatus = {"kind": prompt.kind, "id": prompt.id}
            if prompt.request_id:
                pending["request_id"] = prompt.request_id
            status.update(interaction=prompt.kind, pending_interaction=pending)
        return status

    def _review_controls(self) -> dict[str, Any]:
        requests = self.requests.listed() if self.requests is not None else ()
        status = self._status_fields()
        state = status["state"]
        pending = self.session.pending_interactions
        interaction = pending[0] if pending else None
        root = self.provider.root_id or ""
        verified = self.qualified_operations
        reasons: dict[str, str] = {}
        if not self.can_receive or self.closed.is_set() or self.retiring:
            reasons = dict.fromkeys(("direct", "queue"), "session_unavailable")
        elif self._compacting_input:
            reasons["direct"] = "compaction_in_progress"
            if "queue" not in verified:
                reasons["queue"] = "queue_unverified"
        elif self.provider.input_blocked():
            reasons = dict.fromkeys(("direct", "queue"), "session_control_in_progress")
        else:
            if self._unbound_queue():
                reasons["queue"] = "previous_queue_unconfirmed"
            elif "queue" not in verified:
                reasons["queue"] = "queue_unverified"
            direct = "steer" if root or self.turn is not None else "send"
            if direct not in verified:
                reasons["direct"] = f"{direct}_unverified"
            elif self.steering:
                reasons["direct"] = "busy"
            elif state != "idle" and not (root and self.provider.can_steer):
                reasons["direct"] = "dialog" if state == "needs-input" else "busy"
        modes = [mode for mode in ("queue", "direct") if mode not in reasons]
        work = self.provider.work().copy()
        native_ids = {row["id"] for row in work}
        for ident, entry in self.inputs.queued():
            if ident in native_ids:
                continue
            text = entry.get("queue_text", "")
            label = " ".join(visible_text(text[:160]).split()) or "Queued attachment"
            work.append(
                {
                    "id": ident,
                    "kind": "queued goal clear" if entry.get("goal_clear") else "queued goal command" if entry.get("goal_control") else "queued input",
                    "state": (
                        "paused"
                        if entry["state"] == "queued" and self._queue_paused(entry)
                        else "confirming delivery"
                        if entry["state"] == "unknown"
                        else self.inputs.receipt(entry)["state"]
                    ),
                    "label": (
                        "Clear goal · stop unconfirmed"
                        if entry.get("goal_stop_unconfirmed") else "Clear goal after queued work · selected turn changed"
                        if entry.get("goal_stop_skipped") else "Clear goal"
                        if entry.get("goal_clear") else label
                    ),
                }
            )
        offers = [
            describe_action(
                {
                    key: value
                    for key, value in item.items()
                    if not key.startswith("_")
                },
                "session is retiring"
                if self.retiring
                else "not verified for this provider build and profile"
                if item["operation"] != "workflow.start"
                and item.get("_grant", item["operation"]) not in verified
                else "",
            )
            for item in _goal_delivery.actions(self)
        ]
        if self.can_receive and not self.retiring:
            from ._worktree_repository import offer as repository_offer
            if addition := repository_offer(self.checkout_record):
                offers.append(describe_action({**addition, "target": self.provider.thread_id}))
            if "resume" in verified:
                offers.append(describe_action({"operation": "session.restart", "target": self.restart_target}))
            if self.provider.connected and self.provider.attachment_provider == "Claude":
                offers.append(self.compaction_mode().action(self.provider.thread_id))
            occupied = (
                "save or clear the current draft first" if self.inputs.draft_occupied() else ""
            )
            from ._scratch import registration

            marker = registration(self.results, Path(self.conversation.scope["cwd"]))
            if marker is not None and not marker.exists():
                offers.append(
                    describe_action(
                        {
                            "operation": "project.promote",
                            "target": self.provider.thread_id,
                            "label": "Turn into project",
                            "forms": [{}],
                        }
                    )
                )
            if "queue" in verified:
                paused = self.inputs.data.get("queue_paused") or any(
                    self._queue_paused(entry) for _, entry in self.inputs.queued()
                )
                pause = "queue.resume" if paused else "queue.pause"
                offers.append(
                    describe_action({"operation": pause, "target": self.provider.thread_id})
                )
                for ident, entry in self.inputs.queued():
                    if entry["state"] == "queued":
                        operations = ("queue.remove",) if (
                            entry.get("goal_clear") or entry.get("goal_control") or entry.get("orchestration_mode")
                        ) else ("queue.edit", "queue.remove", "queue.send_now")
                        for operation in operations:
                            offers.append(
                                describe_action(
                                    {"operation": operation, "target": ident},
                                    (
                                        "wait_for_current_turn"
                                        if root
                                        and (
                                            "compact_thread" in entry or entry.get("fresh_context")
                                        )
                                        else reasons.get("direct", "")
                                    )
                                    if operation == "queue.send_now"
                                    else "",
                                )
                            )
            if recall := self._recall_target():
                offers.append(
                    describe_action(
                        {"operation": "queue.recall", "target": recall},
                        "" if self.inputs.queued_note(recall) else occupied,
                    )
                )
            for ident, entry in self.inputs.entries.items():
                if "recalled_draft" in entry:
                    offers.append(
                        describe_action({"operation": "draft.restore", "target": ident}, occupied)
                    )
        history = self.conversation.history
        lifecycle = _app_lifecycle.status(history.db, self.conversation.row) if history else {}
        message_questions: dict[str, MessageQuestion] = {}
        unshown = 0
        if history and self.can_receive and not self.closed.is_set() and not self.retiring and history.native == self.provider.thread_id:
            groups = history.pending_questions()
            if groups:
                routes = self._attachment_types()
                files = bool(
                    "queue" in modes and routes.get("queue")
                    or "direct" in modes and routes.get("steer" if root else "send")
                )
                for group in groups:
                    if not files:
                        group = {
                            **{k: v for k, v in group.items() if k != "allowsAttachments"},
                            "fields": [
                                {k: v for k, v in field.items() if k != "allowsAttachments"}
                                for field in group["fields"]
                            ],
                        }
                    pending.append({
                        "id": group["id"], "kind": group["kind"], "message": group["message"],
                        "work_id": group["workId"], "response_mode": "message",
                        "fields": group["fields"],
                        **({"allows_attachments": True} if files else {}),
                    })
                    try:
                        question = decode(MessageQuestion, encode({
                            key: value for key, value in group.items() if key not in ("kind", "responseMode")
                        }))
                    except ValueError:
                        unshown += 1
                        continue
                    if question.id in message_questions:
                        unshown += 1
                        continue
                    message_questions[question.id] = question
        if self.view.history is not None and _workspace_write.workspace(self) is not None:
            offers.append({"operation": _plan_workspace.OPERATION, "label": "Save plan to workspace"})
        sample = self._context_sample
        resume_compaction = (
            sample.offer() if sample and sample.stale() and "queue" in verified and self.compaction_idle()
            and self.compaction_mode().effective != "off" and not self.dismissed_resume_compaction()
            else None
        )
        limit, recovery = _usage_recovery.controls(self, lifecycle)
        if limit:
            work.append(limit)
            offers.extend(recovery)
        orchestration_modes = []
        if self._dispatch_scope() is not None:
            if "queue" in modes:
                orchestration_modes.append("independent")
            if root and "direct" in modes and isinstance(self.provider, native_controls.ExactSteering):
                orchestration_modes.append("steer")
        suggestion = self.provider.prompt_suggestion
        offer_prompt = (
            suggestion and state == "idle" and not self.parked and not self.retiring
            and suggestion[0] == self.suggestion_run
            and self.latest_native_run == (self.provider.thread_id, self.suggestion_run, "completed")
            and _prompt_suggestions.enabled(self.results, self.conversation.public)
        )
        return {
            "thread": self.provider.thread_id,
            **status,
            "display_title": self.provider.session_title or self.conversation.row.get("initialTitle") or "",
            "additional_directories": self.additional_directories,
            "current_root": root,
            "session_protocol": _SESSION_PROTOCOL,
            "environment_id": self.conversation.environment,
            "workspace": self.provider.review_workspace,
            "model": self.provider.model,
            "effort": self.provider.qualification_settings().get("effort"),
            "orchestration_modes": orchestration_modes,
            "available_modes": modes,
            "unavailable_modes": reasons,
            "work": work,
            "commands": self.provider.commands_catalog(),
            "available_actions": offers,
            **({"prompt_suggestion": {"runId": suggestion[0], "text": suggestion[1]}}
               if offer_prompt and suggestion else {}),
            **({"resume_compaction": resume_compaction} if resume_compaction else {}),
            **(
                {"lifecycle": lifecycle, "issues": history.issues(history.db)} if history else {}
            ),
            "editor_revision": self.session.revision,
            "epoch": self.editor.epoch,
            "editor": self.editor.snapshot(),
            "pending_interaction": interaction,
            "pending_interactions": pending,
            **({"interaction": interaction["kind"]} if interaction else {}),
            **({"awaiting": encode(Awaiting(requests, tuple(message_questions.values()), unshown)).decode()}
               if requests or message_questions or unshown else {}),
        }

    def _page_controls(
        self, controls: dict[str, Any], account: str, state: Literal["page", "ready"]
    ) -> dict[str, Any]:
        from ._worker_feedback import feedback_offers

        return {
            **controls,
            **feedback_offers(self, account, controls["thread"], controls["epoch"]),
            "execution_backend": _EXECUTION_BACKEND,
            "attachment_types": self._attachment_types(),
            "activity": controls["state"],
            "state": state,
        }

    def _stamp_composer(self, response: dict[str, Any]) -> dict[str, Any]:
        response["composer_sequence"] = self._stamp_editor(response["editor"])
        return response

    def _stamp_editor(self, editor: dict[str, Any]) -> int:
        # Custody can change without advancing the content compare-and-swap.
        self._composer_sequence += 1
        editor["observation"] = {"epoch": self.editor.epoch, "sequence": self._composer_sequence}
        return self._composer_sequence

    def _journal_request(self, request: dict[str, Any]) -> dict[str, Any]:
        # The gateway can read this journal after the native writer has exited.
        record = dict(request)
        if record.get("thread") == self.provider.thread_id:
            record["thread"] = self.conversation.public
        record.pop("verified_checkout", None)
        record.pop("verified_thread_references", None)
        return record

    async def _review_action(
        self, request: dict[str, Any], *, before_compact_write: Callable[[], Awaitable[None]] | None = None
    ) -> dict[str, Any]:
        action = request["action_id"]
        entry, fresh = self.inputs.reserve(self._journal_request(request))
        if not fresh:
            return self.inputs.receipt(entry)
        if request.get("goal_command"):
            if not self.can_receive or self.closed.is_set():
                self.inputs.settle(action, "refused", reason="target_changed")
                return self.inputs.receipt(entry)
            try:
                request = _goal_delivery.composer_action(self, request)
            except UnsupportedCapability as error:
                self.inputs.settle(action, "refused", reason=error.reason)
                return self.inputs.receipt(entry)
            # Freeze the native owner and offered action alongside the original input.
            entry["goal_control"] = {key: request[key] for key in ("thread", "operation", "target_id", "arguments")}
            if request["mode"] == "queue" and request["operation"] != "goal.clear":
                if (self.retiring or request["thread"] != self.provider.thread_id
                    or request["epoch"] != self.editor.epoch or "queue" not in self.qualified_operations
                    or request["operation"] not in self.qualified_operations):
                    self.inputs.settle(action, "refused", reason="control_unavailable")
                else:
                    entry["queue_text"] = request["brief"]
                    self.inputs.admit_queue(action, request["brief"])
                    self._wake_queue()
                return self.inputs.receipt(entry)
            self.inputs.save()
        return await self._apply_review_action(request, entry, before_compact_write)

    async def _apply_review_action(
        self, request: dict[str, Any], entry: dict[str, Any],
        before_compact_write: Callable[[], Awaitable[None]] | None = None,
    ) -> dict[str, Any]:
        action = request["action_id"]
        operation = request["operation"]
        target = request.get("target_id", "")
        if not isinstance(target, str):
            self.inputs.settle(action, "invalid", reason="invalid_arguments")
            return self.inputs.receipt(entry)
        verified = self.qualified_operations
        if request["thread"] != self.provider.thread_id or request["epoch"] != self.editor.epoch:
            self.inputs.settle(action, "refused", reason="target_changed")
        elif operation in ("thread.archive", "thread.delete"):
            self.inputs.settle(action, "refused", reason="requires_indexed_retirement")
        elif operation == "message.edit":
            await _prompt_edit.apply(self, request)
        elif operation == "worktree.repository.add":
            from . import _worktree_repository
            args = request.get("arguments")
            if (target != self.provider.thread_id or self.retiring or not self.can_receive
                    or not isinstance(args, dict) or set(args) != {"repository"}):
                self.inputs.settle(action, "refused", reason="target_changed")
            else:
                try:
                    cwd = Path(self.conversation.scope["cwd"])
                    dest = await asyncio.to_thread(
                        _worktree_repository.attach, self.results, self.checkout_record,
                        self.conversation.public, cwd, args["repository"],
                        check_trust=self.provider.attachment_provider == "Claude",
                    )
                    if not dest.is_relative_to(cwd) and not cwd.is_relative_to(dest) and str(dest) not in self.additional_directories:
                        self.pending_checkout_roots.add(str(dest))
                    entry["native_id"] = "checkout/" + action
                    self.inputs.settle(action, "applied", reason=(
                        "The next turn opens the added writable root." if str(dest) in self.pending_checkout_roots else ""
                    ))
                except LaunchRefused as error:
                    self.inputs.settle(action, "refused", reason=error.code)
                except (OSError, KeyError, TypeError, ValueError, subprocess.CalledProcessError):
                    self.inputs.settle(action, "failed", reason="worktree_repository_add_unconfirmed")
        elif operation == "session.restart":
            if request.get("arguments"):
                self.inputs.settle(action, "invalid", reason="invalid_arguments")
            elif (target != self.restart_target or self.retiring or not self.can_receive
                  or self.closed.is_set() or "resume" not in verified):
                self.inputs.settle(action, "refused", reason="target_changed")
            else:
                try:
                    await self.change_session("park", action)
                    entry["native_id"] = self.provider.thread_id
                    self.inputs.settle(action, "applied", reason="Your next message restarts the agent in this conversation.")
                except IncompleteNativeAction as error:
                    entry["native_id"] = error.native_id
                    self.inputs.settle(action, "failed", reason=error.code)
                except UnsupportedCapability as error:
                    self.inputs.settle(action, "failed" if self.parked else "refused", reason=error.reason)
                except (AgentRuntimeError, AgentRuntimeDefect, CodexAppServerResponseError, OSError, TimeoutError):
                    self.inputs.settle(action, "unknown", reason="restart_unconfirmed")
        elif operation == _plan_workspace.OPERATION:
            _plan_workspace.save(self, request, entry)
        elif operation == _idle_compaction.OPERATION:
            args = request.get("arguments", {})
            if (self.retiring or not self.provider.connected or self.provider.attachment_provider != "Claude"
                or target != self.provider.thread_id):
                self.inputs.settle(action, "refused", reason="control_unavailable")
            elif args.keys() != {"scope", "mode"}:
                self.inputs.settle(action, "invalid", reason="invalid_arguments")
            else:
                scope = self.conversation.scope
                try:
                    _idle_compaction.write_mode(self.results, self.conversation.environment,
                        scope["profile"], scope["account"], args["scope"], args["mode"])
                except ValueError:
                    self.inputs.settle(action, "invalid", reason="invalid_arguments")
                else:
                    entry["native_id"] = action
                    self.inputs.settle(action, "applied")
                    self.compaction_changed.set()
        elif (
            operation
            in ("queue.pause", "queue.resume", "queue.edit", "queue.remove", "queue.send_now")
            and not self.retiring
            and self.can_receive
            and "queue" in verified
        ):
            await self._queue_action(request)
        elif operation in _usage_recovery.OPERATIONS:
            await _usage_recovery.apply(self, request, entry)
        elif operation == "project.promote" and not self.retiring and self.provider.connected:
            from ._scratch import promote, unfinished

            if target != self.provider.thread_id or request.get("arguments"):
                self.inputs.settle(action, "invalid", reason="invalid_arguments")
            elif unfinished(self._review_controls()):
                self.inputs.settle(
                    action, "refused", reason="finish or stop the pending work first"
                )
            else:
                try:
                    project = await asyncio.to_thread(
                        promote,
                        self.results,
                        Path(self.conversation.scope["cwd"]),
                        self.socket,
                        self.conversation.row["title"],
                        action,
                    )
                except ValueError as error:
                    self.inputs.settle(action, "refused", reason=str(error))
                except OSError:
                    self.inputs.settle(action, "unknown", reason="project registration unavailable")
                else:
                    self.inputs.entries[action]["native_id"] = project
                    self.inputs.settle(action, "applied")
        elif operation == "queue.recall" and not self.retiring and self.can_receive:
            await self._recall_queue(request)
        elif operation == "draft.restore" and not self.retiring and self.can_receive:
            if request.get("arguments"):
                self.inputs.settle(action, "invalid", reason="invalid_arguments")
        elif (
            self.retiring is not None
            or not self.provider.connected
            or (
                offer := next(
                    (
                        item
                        for item in _goal_delivery.actions(self)
                        if item["operation"] == operation
                        and item.get("target", "") == target
                        and not item.get("reason")
                        and (
                            bool(verified.intersection(WORKFLOW_START_GRANTS.values()))
                            if operation == "workflow.start"
                            else item.get("_grant", operation) in verified
                        )
                    ),
                    None,
                )
            )
            is None
        ):
            self.inputs.settle(action, "refused", reason="control_unavailable")
        elif offer.get("_queued_goal") or (operation == "goal.clear" and request.get("goal_command") and request.get("mode") == "queue"):
            await _goal_delivery.enqueue(self, request, offer)
        elif operation in (
            "thread.change_cwd",
            "claude.cwd.set",
        ) and (reason := self._retirement_blocker(action)):
            self.inputs.settle(action, "refused", reason=reason)
        else:
            saved_init = operation == "preset.command" and offer.get("_project_init") is True
            initializes_project = operation == PROJECT_INIT or saved_init
            preset_permission = (
                offer.get("_permission_preset") if operation == "preset.command" else None
            )
            policy_operation = (
                "settings.permissions" if preset_permission is not None else operation
            )
            changes_mode = policy_operation in ("settings.permissions", "mode.set", "settings.mode")
            policy_history = self.conversation.history if changes_mode else None
            policy_pending = False

            def bind_native_id(native_id: str) -> None:
                if not isinstance(native_id, str) or not native_id:
                    raise ProtocolDefect("The provider did not identify this action")
                if entry.setdefault("native_id", native_id) != native_id:
                    raise ProtocolDefect("The provider identified a different action")

            def record_native_reply(native_id: str) -> None:
                # A native reply can precede confirmation of the requested effect.
                if operation == "claude.background.fork":
                    # The SDK copy and the supervisor job have separate identities.
                    if not _valid_uuid(native_id) or native_id == request["thread"]:
                        raise ProtocolDefect("Claude did not identify a distinct saved fork")
                    if entry.setdefault("saved_fork_root", native_id) != native_id:
                        raise ProtocolDefect("Claude identified a different saved fork")
                else:
                    bind_native_id(native_id)
                if initializes_project:
                    self.inputs.data["occupied"] = True
                self.inputs.save()

            try:
                try:
                    arguments = request.get("arguments", {})
                    if initializes_project:
                        native, state, reason = await native_controls.require(self.provider, native_controls.ProjectInitialization).initialize_project(
                            arguments,
                            action,
                            record_native_reply,
                            **({"preset_target": target} if saved_init else {}),
                        )
                    else:
                        if changes_mode:
                            if policy_history is None:
                                raise UnsupportedCapability(
                                    "Conversation policy storage is unavailable"
                                )
                            try:
                                policy_history.begin_mode(action, policy_operation)
                                policy_pending = True
                            except sqlite3.Error:
                                raise UnsupportedCapability(
                                    "Conversation policy storage is unavailable"
                                ) from None
                        if (
                            operation in ("work.stop", "session.interrupt")
                            and not request.get("orchestration_stop")
                            and target in (self.provider.root_id, self.provider.thread_id)
                            and self.inputs.queued()
                        ):
                            self.inputs.data["queue_paused"] = True
                            self.inputs.save()
                        if request.get("goal_command"):
                            entry["goal_dispatched"] = True
                            self.inputs.save()
                        status_report = ""
                        if operation == "goal.inspect":
                            if arguments:
                                raise InvalidAgentRequest("Goal status takes no arguments")
                            native, status_report = await native_controls.require(self.provider, native_controls.GoalControls).inspect_goal(target)
                        elif (
                            request.get("goal_command") and operation == "goal.set"
                            and self.provider.attachment_provider == "Codex"
                        ):
                            from ._worker_codex import CodexWorker

                            if not isinstance(self.provider, CodexWorker):
                                raise UnsupportedCapability("Codex goals are unavailable")
                            if "objective" in arguments:
                                def record_clear(witness: str) -> None:
                                    entry["previous_goal_cleared"] = True
                                    record_native_reply(witness)
                                native = await self.provider.replace_composer_goal(
                                    target, arguments["objective"], record_clear
                                )
                            else:
                                native, status_report = await self.provider.change_composer_goal_status(
                                    target, arguments["status"]
                                )
                        elif before_compact_write is not None:
                            from . import _claude_controls
                            from ._worker_claude import ClaudeWorker

                            if operation != "compact" or not isinstance(self.provider, ClaudeWorker):
                                raise UnsupportedCapability("Claude compaction unavailable")
                            native = await _claude_controls.apply(
                                self.provider, operation, target, arguments, record_native_reply,
                                compact_id=action, before_compact_write=before_compact_write,
                            )
                        else:
                            native = await native_controls.require(self.provider, native_controls.ProviderActions).act(
                                operation, target, arguments, record_native_reply
                            )
                        if operation in ("thread.rename", "rename_conversation") and (history := self.conversation.history):
                            from . import _thread_title

                            _thread_title.manual(history.db, self.conversation.row, arguments["name"].strip())
                        if policy_history is not None:
                            bind_native_id(native)
                            policy_history.remember_mode(
                                action,
                                entry["digest"],
                                native,
                                policy_operation,
                                {**arguments, "preset": preset_permission}
                                if preset_permission is not None
                                else arguments,
                                self.provider.qualification_settings().get(
                                    "permission_before_plan"
                                    if arguments.get("mode") == "plan"
                                    else "permission_mode"
                                ),
                            )
                        state = "applied"
                        reason = (
                            SESSION_DIAGNOSTIC_STARTED if operation in SESSION_DIAGNOSTICS else ""
                        )
                        if status_report:
                            reason = " ".join(status_report.split()).encode()[:220].decode("utf-8", "ignore")
                except IncompleteNativeAction as error:
                    native, state, reason = error.native_id, "failed", error.reason
                if native or not initializes_project or state != "unknown":
                    bind_native_id(native)
            except asyncio.CancelledError:
                self.inputs.settle(action, "unknown", reason="outcome_unconfirmed")
                raise
            except InvalidAgentRequest:
                self.inputs.settle(action, "invalid", reason="invalid_arguments")
            except UnsupportedCapability as error:
                self.inputs.settle(action, "refused", reason=error.reason)
            except AgentRuntimeError as error:
                if error.code in (
                    "native_history_referenced",
                    "import_source_changed",
                    "import_destination_changed",
                    "import_review_changed",
                    "workspace_trust_required",
                    "conversation_not_saved",
                    "background_permission_required",
                    "background_session_permissions",
                    "turn_ended_before_stop",
                ):
                    self.inputs.settle(action, "refused", reason=error.code)
                elif error.code in (
                    "background_writer_not_started",
                    "background_writer_unconfirmed",
                ):
                    self.inputs.settle(action, "unknown", reason=error.code)
                else:
                    self.inputs.settle(action, "unknown", reason="outcome_unconfirmed")
            except Exception:
                self.inputs.settle(action, "unknown", reason="outcome_unconfirmed")
            else:
                self.inputs.settle(action, state, reason=reason)
            finally:
                if (
                    policy_pending
                    and policy_history is not None
                    and entry.get("state") in ("invalid", "refused")
                ):
                    # A storage error leaves the conservative recovery fence in place.
                    with suppress(sqlite3.Error):
                        policy_history.cancel_mode(action)
                self.compaction_changed.set()
                if any(entry["state"] == "queued" for entry in self.inputs.entries.values()):
                    self._wake_queue()
        return self.inputs.receipt(entry)

    async def _observe_binding(self, action: str) -> None:
        entry = self.inputs.entries[action]
        if entry.get("goal_clear"):
            if entry["state"] == "unknown" and entry["thread"] == self.conversation.public:
                await _goal_delivery.observe(self, action, entry)
            return
        if entry.get("goal_control"):
            # Model turns cannot establish the outcome of a native goal operation.
            return
        if (
            entry.get("limit_change")
            and entry["state"] in ("claimed", "unknown")
            and entry["thread"] == self.conversation.public
        ):
            done = _app_lifecycle.read(
                self.results, self.conversation.row, action, entry["limit_change"]
            )
            if done["state"] in ("applied", "refused"):
                if done["state"] == "applied":
                    entry["native_id"] = entry["limit_change"]["expectedLatestRunId"]
                self.inputs.settle(action, done["state"], reason=done.get("reason", ""))
            return
        if (
            entry.get("operation") == "project.promote"
            and entry["state"] in ("claimed", "unknown")
            and entry["thread"] == self.conversation.public
        ):
            from ._scratch import registration

            cwd = Path(self.conversation.scope["cwd"])
            marker = registration(self.results, cwd)
            if marker:
                try:
                    saved = json.loads(marker.read_bytes())
                except (OSError, ValueError):
                    return
                if saved.get("action") == action and saved.get("cwd") == str(cwd):
                    entry["native_id"] = cwd.name
                    self.inputs.settle(action, "applied")
            return
        if (
            entry["thread"] != self.conversation.public
            or not self.provider.connected
            or entry.get("accepted_item")
            or entry["state"] not in ("claimed", "unknown", "accepted", "steered")
            or not (entry.get("start_dispatched") or entry.get("steer_root"))
        ):
            return
        read = self.binding_reads.get(action)
        if read is None:
            read = asyncio.create_task(self._read_binding(action, entry))
            self.binding_reads[action] = read
            read.add_done_callback(lambda _: self.binding_reads.pop(action, None))
        # Bound the status response, not the lifetime of a native history read.
        done, _ = await asyncio.wait((read,), timeout=0.8)
        if done:
            read.result()

    async def _read_binding(self, action: str, entry: dict[str, Any]) -> None:
        provider, view = self.provider, self.view
        salt = view.cursor_salt

        def current() -> bool:
            return self.provider is provider and self.view is view and view.cursor_salt == salt and not view.cut_pending

        if view.cut_pending or entry.get("files_native", provider.thread_id) != provider.thread_id:
            return
        try:
            if "compact_thread" in entry:
                if entry["compact_thread"] == self.provider.thread_id:
                    if boundary := await native_controls.require(self.provider, native_controls.Compaction).compact_boundary(action):
                        self._record(action, "accepted", root=action, item=boundary)
                        self._track_result(action)
                        self._wake_queue()
                return
            staged = entry.get("attachment_input")
            if staged:
                expected = await self._load_attachments(staged)
            elif isinstance(text := entry.get("payload"), str):
                expected = ComposedInput(text, ())
            else:
                expected = None
            if expected is not None and composed_digest(expected) != entry["payload_sha256"]:
                return
            if offer := entry.get("mcp_context"):
                from ._mcp_app_context import project

                history = self.conversation.history
                if history is None or offer["session"] != history.session or history.native != provider.thread_id:
                    return
                expected = project(expected or ComposedInput(offer["base_text"], ()), offer)
                if composed_digest(expected) != entry["mcp_payload_sha256"]:
                    return
            if entry.get("queued") and entry.get("payload_sha256") and not entry.get("native_id"):
                # Check live custody before scanning the retained conversation.
                try:
                    pending = await native_controls.require(provider, native_controls.NativeQueue).queued_item(
                        action, entry.get("mcp_payload_sha256") or entry["payload_sha256"], expected
                    )
                except CodexAppServerResponseError:
                    pending = None
                if (
                    pending
                    and current()
                    and entry["state"] in ("claimed", "unknown")
                    and not entry.get("accepted_item")
                ):
                    entry["native_id"] = pending
                    self.inputs.save()
                    return
            hint = entry.get("actual_root") or entry.get("steer_root") or ""
            position = await provider.delivery_position(action, expected, hint)
            if not position or not all(position):
                return
            root, item = position
            if entry.get("orchestration_mode") == "steer" and entry.get("steer_root") != root:
                return
            if entry.get("actual_root") and entry["actual_root"] != root:
                return
            if entry.get("steer_root") == root:
                state = "steered"
            elif entry.get("queued") and not entry.get("sent_now"):
                state = "accepted"
            else:
                state = await provider.delivery_status(action, root, expected)
        except (
            AgentRuntimeError,
            AgentRuntimeDefect,
            CodexAppServerResponseError,
            OSError,
            TimeoutError,
            ValueError,
        ):
            return
        if (
            current()
            and state in ("accepted", "steered")
            and entry["state"] in ("claimed", "unknown", "accepted", "steered")
            and not entry.get("accepted_item")
        ):
            moved = entry.get("steer_root") and entry["steer_root"] != root
            self._record(action, state, root=root, item=item, reason="next_turn" if moved else "")
            self._wake_queue()

    async def _compaction_history(self) -> str:
        history = self.conversation.history
        try:
            if history and history.has_messages():
                return ""
            # An imported thread can have native messages before Skid has opened its transcript.
            cursor = ""
            async with asyncio.timeout(5):
                while True:
                    page = await self.provider.page(cursor, "desc")
                    if not isinstance(page, dict) or not isinstance(
                        rows := page.get("blocks"), list
                    ):
                        return "compaction_history_unavailable"
                    for row in rows:
                        source = row.get("source") if isinstance(row, dict) else None
                        if not isinstance(source, dict):
                            return "compaction_history_unavailable"
                        if source.get("itemKind") in (
                            "user",
                            "assistant",
                            "image",
                            "document",
                            "tool_use",
                            "tool_result",
                            "userMessage",
                            "agentMessage",
                            "contextCompaction",
                        ):
                            return ""
                    following = page.get("next_cursor", "")
                    if not isinstance(following, str) or following and following == cursor:
                        return "compaction_history_unavailable"
                    if not following:
                        return "start_a_conversation_before_compacting"
                    cursor = following
        except (
            AgentRuntimeError,
            AgentRuntimeDefect,
            CodexAppServerResponseError,
            sqlite3.Error,
            OSError,
            TimeoutError,
            KeyError,
            TypeError,
            ValueError,
        ):
            return "compaction_history_unavailable"

    async def _review_input(self, request: dict[str, Any]) -> dict[str, Any]:
        if request.get("goal_command"):
            return await self._review_action(request)
        action, mode = request["action_id"], request["mode"]
        entry, fresh = self.inputs.reserve(self._journal_request(request))
        if not fresh:
            return self.inputs.receipt(entry)
        if self.interactive_only and (
            request.get("interactive") is not True or request.get("automatic") or request.get("scope") == "child"
        ):
            self._record(action, "refused", reason="account_unverified")
            return self.inputs.receipt(entry)
        if app := request.get("mcp_app_source"):
            from . import _mcp_apps

            grant = await _mcp_apps.live(self, self.conversation.public, app, {"method": "app/authorize", "params": {}})
            if grant["state"] != "ok":
                self._record(action, "refused", reason="mcp_app_" + grant["state"])
                return self.inputs.receipt(entry)
        scope = request.get("scope", "")
        fresh_context = request.get("fresh_context", False)
        explicit_compact = (
            compact_instructions(request["brief"]) if request.get("compact_command") else None
        )
        if fresh_context or explicit_compact is not None:
            mode = "queue"
        composed = None
        brief = request.get("brief", "")
        if not request.get("automatic") and scope in ("main", "note"):
            brief = trim_prompt(brief)
        references = request.get("thread_references", [])
        attachments = request.get("attachments", [])
        operation = (
            "queue" if mode == "queue" else "steer" if request.get("observed_root") else "send"
        )
        attachment_types = self._attachment_types().get(operation, ()) if attachments else ()
        media_unavailable = any(part["mediaType"] not in attachment_types for part in attachments)
        group = request.get("message_question")
        rich_question = (
            not group and mode == "direct"
            and self.provider.blocking_question
            and (bool(references) or media_unavailable)
        )
        references_valid = True
        if references and not rich_question:
            try:
                brief = self.conversation.resolve_references(
                    brief, references, request.get("verified_thread_references", []), action
                )
            except (KeyError, TypeError, ValueError):
                references_valid = False
        attachment_error = ""
        if attachments and not rich_question:
            if not attachment_sizes_fit(attachments):
                attachment_error = "attachment_input_limit"
            elif media_unavailable and not group:
                attachment_error = "attachment_type_unavailable"
            else:
                try:
                    composed = await self._load_attachments({**request, "brief": brief})
                    if not group:
                        self.provider.validate_input(composed, operation)
                except InvalidAgentRequest:
                    attachment_error = "attachment_input_limit"
                except (OSError, ValueError):
                    attachment_error = "sealed_attachments_invalid"
        destination_valid = True
        if "sealed_input" in request:
            try:
                async with asyncio.timeout(4):
                    settings = await self.provider.capture_settings()
                    destination_valid = (
                        settings.get("model") == request["sealed_input"]["effectiveModel"]
                    )
            except (AgentRuntimeError, AgentRuntimeDefect, OSError, TimeoutError):
                destination_valid = False
        if entry["state"] != "claimed":
            return self.inputs.receipt(entry)
        compact_item = request.get("compact_before_send", "")
        sample = await self.claude_context_sample() if compact_item else None
        active_root = self.provider.root_id or ""
        if group:
            if mode == "direct" and (
                request.get("observed_root", "") != active_root
                or "direct" in self._review_controls()["unavailable_modes"]
                or media_unavailable
                or any(other.get("fresh_context") for _, other in self.inputs.queued())
            ):
                mode = "queue"
                operation = "queue"
            if composed is not None:
                if any(p["mediaType"] not in self._attachment_types().get(operation, ()) for p in attachments):
                    attachment_error = "attachment_type_unavailable"
                else:
                    try:
                        self.provider.validate_input(composed, operation)
                    except InvalidAgentRequest:
                        attachment_error = "attachment_input_limit"
        if (
            request["thread"] != self.provider.thread_id
            or not self.can_receive
            or self.closed.is_set()
            or self.retiring
            or scope in ("main", "note")
            and request.get("epoch") != self.editor.epoch
        ):
            self._record(action, "refused", reason="target_changed")
        elif group and not self._owns_message_question(group):
            self._record(action, "refused", reason="message_question_closed")
        elif explicit_compact is not None and fresh_context:
            self._record(action, "refused", reason="start_a_conversation_before_compacting")
        elif explicit_compact and self.provider.attachment_provider == "Codex":
            self._record(action, "refused", reason="compaction_instructions_unsupported")
        elif explicit_compact is not None and not self._composer_compaction_available():
            self._record(action, "refused", reason="compaction_unavailable")
        elif (
            explicit_compact is not None
            and not active_root
            and not self.inputs.queued()
            and (reason := await self._compaction_history())
        ):
            self._record(action, "refused", reason=reason)
        elif request.get("orchestration_mode") and (
            (dispatch_scope := self._dispatch_scope()) is None
            or request["orchestration_mode"] == "steer" and not isinstance(self.provider, native_controls.ExactSteering)
        ):
            self._record(action, "refused", reason="orchestration_unavailable")
        elif not destination_valid:
            self._record(action, "refused", reason="model_changed")
        elif compact_item and (
            not sample or sample.item != compact_item or not sample.stale() or not self.compaction_idle()
            or not self.provider.permits("queue")
            or self.compaction_mode().effective == "off" or self.dismissed_resume_compaction()
            or brief.strip().casefold().split(maxsplit=1)[:1] == ["/compact"]
        ):
            self._record(action, "refused", reason="compaction_context_changed")
        elif "sealed_input" in request and (
            self.turn is not None
            or self.steering
            or self.provider.busy()
            or self.editor.data.get("occupied")
            or any(
                key != action
                and prior["state"] in ("accepted", "steered", "unknown", "queued", "claimed")
                for key, prior in self.inputs.entries.items()
            )
        ):
            self._record(action, "refused", reason="child_first_input_only")
        elif unavailable := self._review_controls()["unavailable_modes"].get(mode):
            self._record(action, "refused", reason=unavailable)
        elif (
            mode == "direct"
            and not active_root
            and any(other.get("fresh_context") for _, other in self.inputs.queued())
        ):
            self._record(action, "refused", reason="fresh_context_queued")
        elif mode == "direct" and request.get("observed_root", "") != active_root:
            self._record(action, "refused", reason="turn_changed")
        elif rich_question:
            self._record(action, "refused", reason="question_text_only")
        elif not references_valid:
            self._record(action, "refused", reason="thread_reference_unavailable")
        elif attachment_error:
            self._record(action, "refused", reason=attachment_error)
        else:
            if explicit_compact is not None:
                entry["compact_thread"] = self.provider.thread_id
            if fresh_context:
                entry["fresh_context"] = True
            if request.get("orchestration_mode") == "steer":
                entry["dispatch_scope"] = dispatch_scope
            entry["authored_text"] = request.get("brief", "")
            if segments := request.get("source_segments"):
                entry["source_segments"] = segments
            if offsets := request.get("source_offsets"):
                entry["source_offsets"] = offsets
            if references:
                entry["thread_references"] = references
            if composed is not None:
                text = composed
                self.inputs.bind_attachments(
                    action, {**request, "thread": self.conversation.public, "brief": brief}, composed
                )
            elif "sealed_input" in request:
                from ._context_transfer import load_context

                try:
                    text = load_context(self.results, request, self.socket_name)
                except (OSError, ValueError):
                    self._record(action, "refused", reason="sealed_input_invalid")
                    return self.inputs.receipt(entry)
            else:
                text = (
                    workflow_prompt(brief, entry["output_schema"]) if "output_schema" in entry else brief
                )
            if mode == "queue" and not compact_item:
                entry["queue_text"] = request.get("brief", "")
                history = self.conversation.history
                if entry.get("automatic") == "pull-request-watch":
                    from . import _pull_watch

                    if not history or not _pull_watch.admit(
                        history.db, self.results, self.conversation.row, action, self.editor.epoch, brief,
                        lambda: self.inputs.admit_queue(action, text),
                    ):
                        self._record(action, "refused", reason="watch_notice_inactive")
                        return self.inputs.receipt(entry)
                else:
                    self.inputs.admit_queue(
                        action, text, dispatch_scope=dispatch_scope if request.get("orchestration_mode") else None
                    )
                    if history:
                        _app_lifecycle.sent(history.db, scheduled=entry.get("automatic") == "schedule")
                self.queue_held_for_restart = False
                self._wake_queue()
                return self.inputs.receipt(entry)
            event = self.review_changed[action] = asyncio.Event()
            starting = not active_root and self.turn is None
            if starting:
                self.turn = asyncio.create_task(self._turn(text, action, compact=sample))
            else:
                self.steering = asyncio.create_task(self._review_steer(text, action, active_root))
            try:
                async with asyncio.timeout(2 if scope == "child" else 25):
                    if starting:
                        while not event.is_set():
                            try:
                                async with asyncio.timeout(0.25):
                                    await event.wait()
                            except TimeoutError:
                                await self._observe_binding(action)
                    else:
                        await event.wait()
            except TimeoutError:
                pass
            finally:
                self.review_changed.pop(action)
        return self.inputs.receipt(entry)

    async def _portable_input(self, text: Input, action: str, queued: bool) -> Input:
        from ._portable_handoff import selection, slash

        history = self.conversation.history
        if not history:
            return text
        provider = self.provider
        if provider.attachment_provider == "Claude" and slash(text):
            return text
        plan = selection(
            history,
            self.conversation.environment,
            text,
            window=getattr(provider, "portable_window", None),
            used=getattr(provider, "portable_used", None),
        )
        if not plan:
            return text
        from ._worker_codex import CodexWorker

        if isinstance(provider, CodexWorker):

            def dispatch() -> None:
                provider.require_permits("queue" if queued else "send")
                with history.db:
                    history.db.execute(
                        "UPDATE handoffs SET delivered=-1 WHERE id=? AND destination=?",
                        (plan.switch, history.session),
                    )

            response = await provider.client.request(
                "thread/inject_items",
                {
                    "threadId": provider.thread_id,
                    "items": plan.response_items(),
                },
                on_write=dispatch,
            )
            if response != {}:
                raise ProtocolDefect("Codex did not confirm historical context")
            with history.db:
                history.db.execute(
                    "UPDATE handoffs SET delivered=1 WHERE id=? AND destination=?",
                    (plan.switch, history.session),
                )
            return text
        from ._worker_claude import ClaudeWorker

        if not isinstance(provider, ClaudeWorker):
            raise ProtocolDefect("unsupported portable history receiver")

        def begin_inline(ident: str) -> None:
            entry = self.inputs.entries.get(ident)
            if entry and (switch := entry.get("portable_inline")):
                with history.db:
                    claimed = history.db.execute(
                        "UPDATE handoffs SET delivered=-1 WHERE id=? AND destination=? AND delivered=0",
                        (switch, history.session),
                    )
                    if claimed.rowcount != 1:
                        raise ValueError("historical delivery is already claimed")

        provider.on_input = begin_inline
        self.inputs.entries[action]["portable_inline"] = plan.switch
        self.inputs.save()
        return plan.inline(text)

    async def _turn(
        self, text: Input, action: str, *, queued: bool = False,
        compact: _idle_compaction.ClaudeContextSample | None = None,
    ) -> None:
        original_text = text
        prior = bool(self.inputs.data.get("occupied"))
        provider_admitted = False
        restored_draft = bool(self.inputs.editor.get("restoredFiles"))
        outcome_binding = None
        try:
            grants = self.qualified_operations
            if queued and self.retiring:
                if self.inputs.entries[action].get("dispatch_epoch"):
                    self._record(action, "refused", reason="session_unavailable")
                return
            if not queued and self.inputs.entries[action].get("message_question") and (
                self.provider.root_id or "send" not in grants
            ):
                self._queue_message_question(action, text)
                return
            if (
                self.retiring is not None
                or ("queue" if queued else "send") not in grants
                or not queued
                and self.provider.busy()
                and "steer" not in grants
            ):
                self._record(action, "refused", reason="control_unavailable")
                return
            if compact:
                self._compacting_input = action
                compact_id = str(uuid5(UUID(action), "compact-before-send"))
                receipt = await self.compact_sample(compact, compact_id, excluding=action)
                if receipt["state"] != "applied" or not receipt.get("native_id"):
                    state = "refused" if receipt["state"] in ("refused", "invalid") else "unknown"
                    self._record(action, state, reason=receipt.get("reason") or "compaction_unconfirmed")
                    return
            if self.inputs.entries[action].get("fresh_context"):
                history = self.conversation.history
                if (
                    history is None
                    or self.provider.review_workspace != self.conversation.scope["cwd"]
                ):
                    self._record(action, "refused", reason="fresh_context_unavailable")
                    return
                previous = history.fresh_destination(action)
                if previous is None:
                    await self.change_session("fresh", action)
                elif previous != self.provider.thread_id:
                    self._record(action, "refused", reason="target_changed")
                    return
            if (group := self.inputs.entries[action].get("message_question")) and not self._owns_message_question(group):
                self._record(action, "refused", reason="message_question_closed")
                return
            if not self._prepare_prompt_files(action):
                return
            if self.parked or self.pending_checkout_roots and not self.provider.busy():
                try:
                    await self.change_session("resume" if self.parked else "roots", action)
                    self.pending_checkout_roots.difference_update(self.additional_directories)
                except UnsupportedCapability as error:
                    self._record(action, "refused", reason=error.reason)
                    return
            entry = self.inputs.entries[action]
            command = (
                compact_instructions(text)
                if "compact_thread" in entry and isinstance(text, str)
                else None
            )
            if "compact_thread" in entry and (
                command is None or entry["compact_thread"] != self.provider.thread_id
            ):
                self._record(action, "refused", reason="target_changed")
                return
            if command is not None and (reason := await self._compaction_history()):
                self._record(action, "refused", reason=reason)
                return
            if command is None:
                try:
                    await _prompt_edit.capture(self, action)
                except (OSError, ValueError, sqlite3.Error):
                    # A missing original disables its later edit, not this send.
                    pass
            if history := self.conversation.history:
                history.occupy()
            try:
                if command is None:
                    text = await self._portable_input(text, action, queued)
            except ValueError:
                self._record(action, "refused", reason="portable_context_unavailable")
                return
            if self.retiring:
                if not queued or entry.get("dispatch_epoch"):
                    self._record(action, "refused", reason="session_unavailable")
                return
            recovery = entry.get("operation") == "usage.resume"
            if entry.get("scheduled_limit"):
                if not _usage_recovery.still_claimed(self, action, entry):
                    self._record(action, "refused", reason="usage_limit_changed")
                    return
            elif recovery:
                history = self.conversation.history
                _, offers = _usage_recovery.controls(
                    self, _app_lifecycle.status(history.db, self.conversation.row) if history else {}, attempt=action
                )
                if not any(
                    offer["operation"] == "usage.resume"
                    and offer["target"] == entry["limit_target"]
                    for offer in offers
                ):
                    self._record(action, "refused", reason="usage_limit_changed")
                    return
            self.inputs.data["occupied"] = True
            if command is not None or isinstance(text, str) and text.strip().lower() == "/logout":
                entry["native_maintenance"] = True
            if entry.get("queue_model") and not await _queue_edit.select_model(self, action):
                return
            if self.provider.connected:
                entry["start_dispatched"] = True
            if queued:
                entry["state"] = "claimed"
            self.inputs.save()
            try:

                def admitted(root: str, item: str = "", *, steered: bool = False) -> None:
                    nonlocal provider_admitted, outcome_binding
                    provider_admitted = True
                    if root and item:
                        outcome_binding = (root, item)
                        entry = self.inputs.entries[action]
                        if entry["state"] == "claimed" or (
                            entry["state"] == "accepted" and item and not entry.get("accepted_item")
                        ):
                            self._record(
                                action, "steered" if steered else "accepted", root=root, item=item
                            )

                if not self.provider.connected:
                    outcome = Outcome("failed", "unavailable")
                elif command is not None:
                    self._compacting_input = action
                    await native_controls.require(self.provider, native_controls.Compaction).compact(action, command, admitted)
                    outcome = Outcome("answered", answer="conversation compacted")
                elif queued or recovery or compact:
                    # Native queue admission always starts a distinct turn, even if automatic work wins a race.
                    outcome = await native_controls.require(self.provider, native_controls.NativeQueue).enqueue(self._model_context(action, text, operation="queue"), action, admitted)
                else:
                    outcome = await self.provider.run(self._model_context(action, text, operation="start"), admitted, action)
            except UnsupportedCapability as error:
                if error.reason == "message_question_needs_queue":
                    self._queue_message_question(action, original_text)
                    return
                outcome = Outcome("failed", error.reason)
            except (AgentRuntimeError, AgentRuntimeDefect, CodexAppServerResponseError, OSError):
                outcome = Outcome("unknown", "outcome_unconfirmed")
                if not self.provider.connected:
                    self.closed.set()
            definitive_refusal = outcome.reason in (
                "question_text_only",
                "message_question_closed",
                "busy",
                "provider_refused",
                "dispatch_scope_changed",
                "workspace_changed",
                "session_closing",
                "control_unavailable",
                "compaction_instructions_unsupported",
                "start_a_conversation_before_compacting",
                "unavailable",
                "capacity_refused",
            )
            if (
                definitive_refusal
                and not prior
                and not provider_admitted
                and self.inputs.entries[action]["state"] == "claimed"
            ):
                self.inputs.data["occupied"] = False
                self.inputs.save()
            if self.inputs.entries[action]["state"] == "claimed":
                if definitive_refusal:
                    self._record(action, "refused", reason=outcome.reason)
                else:
                    self._record(action, "unknown")
            entry = self.inputs.entries[action]
            if outcome_binding == (entry.get("actual_root"), entry.get("accepted_item")) and entry[
                "state"
            ] in ("accepted", "steered"):
                self._finish_result(action, entry["actual_root"], outcome)
        except Exception:
            if self.inputs.entries[action]["state"] == "claimed":
                self._record(action, "unknown", reason="outcome_unconfirmed")
            if not self.provider.connected:
                self.closed.set()
        finally:
            if self._compacting_input == action:
                self._compacting_input = ""
            self.turn = None
            if (restored_draft or self.inputs.entries[action]["state"] == "refused") and self.conversation.history:
                await _prompt_edit.discard_stale(self, self.conversation.history)
            if not queued and self.inputs.queued() and not self.parked:
                self._wake_queue()
            self.compaction_changed.set()

    async def _archive_page(
        self, cursor: str, direction: str, thread: str, work_id: str = ""
    ) -> dict[str, Any]:
        from ._review_items import in_conversation
        from ._review_view import child_cursor

        wrapped = cursor.startswith("child:")
        if wrapped:
            address = json.loads(cursor.removeprefix("child:"))
            if not (
                isinstance(address, list)
                and len(address) == 2
                and all(isinstance(v, str) for v in address)
            ):
                raise ValueError("invalid child cursor")
            child, cursor = address
            if not child or work_id and child != work_id:
                raise SessionMismatch("The cursor belongs to another child")
            work_id = child
        if not work_id:
            history = self.conversation.history
            if history is not None and history.uses_app_timeline():
                from ._worker_codex import CodexWorker

                page = history.timeline(cursor, direction)
                if isinstance(self.provider, CodexWorker):
                    await history.confirm_codex_rows(page, self.provider.app_items)
                return page
            if history is not None:
                return await history.merged_page(self.provider.page, cursor, direction, "")
            return await self.provider.page(cursor, direction)

        async def child_page(native: str, walk: str) -> dict[str, Any]:
            page = await self.provider.page(native, walk, work_id=work_id)
            for row in page["blocks"]:
                source = row["source"]
                if source.get("provider") == "codex":
                    if source.get("nativeThread", source["thread"]) != work_id or source[
                        "thread"
                    ] not in (thread, work_id):
                        raise SessionMismatch("The provider returned a different child thread")
                elif wrapped or row.get("workId") != work_id or source.get("thread") != thread:
                    raise SessionMismatch("The provider returned a different work scope")
            return {**page, "blocks": [in_conversation(row, thread) for row in page["blocks"]]}

        history = self.conversation.history
        page = (
            await history.merged_page(child_page, cursor, direction, work_id)
            if history
            else await child_page(cursor, direction)
        )
        if wrapped:
            for key in ("next_cursor", "previous_cursor"):
                if position := page.get(key):
                    page[key] = child_cursor(work_id, position)
        return page

    def session_background_work(self) -> bool:
        return any(
            row["kind"] in ("child", "workflow", "phase", "shell", "background", "hook")
            and row["state"].lower()
            not in (
                "completed",
                "complete",
                "done",
                "failed",
                "interrupted",
                "idle",
                "stopped",
                "killed",
                "closed",
                "notloaded",
            )
            for row in self.provider.work()
        )

    async def _view_page(self, request: dict[str, Any], account: str) -> dict[str, Any]:
        from ._app_history import PRIOR_NATIVE_COVERAGE_UNVERIFIED
        from ._review_items import in_conversation

        thread = self.provider.thread_id
        if selection := request.get("detail"):
            choices = request.keys() & {"raw_offset", "plan_offset", "figure", "linked_file_index"}
            work = request.get("work_id", "")
            if (
                set(request) - choices - {"work_id"} != {"op", "account", "thread", "epoch", "detail"}
                or ("work_id" in request and ("raw_offset" not in choices or not isinstance(work, str) or not work))
                or len(choices) > 1
                or any(type(request[key]) is not int or request[key] < 0
                       for key in choices - {"figure"})
                or not isinstance(selection, dict)
                or set(selection) != {"sourceThreadId", "sourceItemId", "revision"}
                or not all(isinstance(value, str) for value in selection.values())
            ):
                return {"state": "invalid"}
            if account != self.input_account or request["thread"] != thread:
                return {"state": "changed"}
            if request["epoch"] != self.editor.epoch:
                return {"state": "stale"}
            history = self.view.history
            if history is None:
                return {"state": "unavailable"}
            if "raw_offset" in request:
                detail = history.record_page(selection, request["raw_offset"])
                if detail is None or work and detail.get("workId") != work:
                    return {"state": "position_unavailable"}
                return {"state": "page", "thread": thread, "epoch": self.editor.epoch, "work_id": work, "blocks": [detail]}
            detail = history.item_detail(selection, link_index=request.get("linked_file_index"))
            if detail is None:
                return {"state": "position_unavailable"}
            if "figure" in request:
                if not isinstance(request["figure"], dict):
                    return {"state": "invalid"}
                figure = await _reply_figures.page(history, detail, selection, request["figure"])
                if account != self.input_account or thread != self.provider.thread_id or history is not self.view.history:
                    return {"state": "changed"}
                if request["epoch"] != self.editor.epoch:
                    return {"state": "stale"}
                if figure is None:
                    return {"state": "position_unavailable"}
                detail = {**detail, "visibleText": "", "figure": figure}
            detail.pop("assetManifest", None)
            if "linked_file_index" in request or detail.get("figures") and len(detail["visibleText"].encode()) > 64 * 1024:
                # Target selection needs only the source address and its exact offer.
                detail = {**detail, "visibleText": ""}
            if "plan_offset" in request:
                from ._proposed_plan import export_page

                try:
                    chunk = export_page(detail, selection, request["plan_offset"])
                except ValueError:
                    return {"state": "position_unavailable"}
                detail = {**detail, "visibleText": "", "planExport": chunk}
            return {
                "state": "page",
                "thread": thread,
                "epoch": self.editor.epoch,
                "blocks": [detail],
            }
        latest = request.get("latest", False)
        cursor = request.get("cursor", "")
        seek = request.get("seek")
        since = request.get("since", "")
        delta = request.get("delta", False)
        work_id = request.get("work_id", "")
        if (
            request.keys()
            - {"op", "account", "thread", "latest", "cursor", "seek", "since", "delta", "work_id"}
            or not isinstance(latest, bool)
            or not isinstance(cursor, str)
            or not isinstance(since, str)
            or not isinstance(delta, bool)
            or not isinstance(work_id, str)
            or len(work_id.encode()) > 256
            or "\0" in work_id
            or work_id
            and not request.get("thread")
            or delta
            and not since
            or seek is not None
            and not isinstance(seek, dict)
            or int(latest) + int(bool(cursor)) + int(seek is not None) != 1
            or not latest
            and (not request.get("thread") or since or delta)
        ):
            return {"state": "invalid"}
        if request.get("thread", thread) != thread:
            return {"state": "changed"}

        view = self.view

        async def read(native: str, direction: str) -> dict[str, Any]:
            if self.parked and (history := self.conversation.history):
                page = history.timeline(native, direction)
            elif self.provider.connected:
                page = await self._archive_page(native, direction, thread)
            elif native:
                raise WindowExpired
            else:
                return {"blocks": [], "next_cursor": ""}
            for turn in page.pop("turns", ()):
                view.read_turn(thread, turn)
            return page

        def live_rows() -> list[dict[str, Any]]:
            if not self.provider.connected:
                return []
            rows = [
                in_conversation({**row, "source": dict(row.get("source", {}))}, thread)
                for row in self.provider.live_blocks()
            ]
            if history := self.conversation.history:
                return [history.display(row) if row.get("role") == "prompt" else row for row in rows]
            return rows

        def controls_revision(controls: dict[str, Any]) -> str:
            # Lifecycle stamps each read, including two reads of the same state.
            lifecycle = dict(controls.get("lifecycle", {}))
            lifecycle.pop("observedAt", None)
            return json.dumps({**controls, "lifecycle": lifecycle}, sort_keys=True)

        try:
            if not work_id:
                await self.claude_context_sample()
            view.pin(account, thread)
            if view.cut_pending:
                return {"state": "unavailable"}
            if work_id:
                view.scopes = self.work_views
                salt = view.cursor_salt
                scoped = await self._work_view_page(
                    work_id, account, thread, latest, cursor, seek, since, delta
                )
                if view.cut_pending or salt != view.cursor_salt:
                    return {"state": "expired"}
                return scoped
            if latest:
                async with view.lock:
                    # Freeze before reading the transcript. A later completion changes
                    # this native revision and cannot be cleared by this display.
                    read_revision = (
                        await self.provider.unread_revision()
                        if self.provider.connected and "thread.read" in self.qualified_operations
                        else ""
                    )
                    gaps: set[str] = set()
                    for _ in range(3):
                        generation = view.generation
                        connected = self.provider.connected
                        live = live_rows()
                        before = controls_revision(self._review_controls())
                        history = self.conversation.history
                        mixed = connected and not self.parked and history is not None and not history.uses_app_timeline()
                        head, gaps = await view.head(read, thread, reconcile=not mixed)
                        page = await view.page(read, "", account, head=head)
                        gaps.update(page.get("gaps", ()))
                        controls = self._review_controls()
                        if (
                            generation == view.generation
                            and connected == self.provider.connected
                            and live == live_rows()
                            and before == controls_revision(controls)
                        ):
                            view.show_live(page, live, account, thread, gaps)
                            break
                    else:
                        # A continuously advancing stream cannot provide a
                        # verified splice. Keep the native read and label the gap.
                        page = await view.page(read, "", account)
                        controls = self._review_controls()
                        gaps.add("snapshot_changed_during_read")
                    if not self.can_receive:
                        gaps.add("provider_connection_lost")
                    if self.provider.thread_id != thread:
                        return {"state": "changed"}
                    if view.cut_pending:
                        return {"state": "unavailable"}
                    page.update(self._page_controls(controls, account, "page"))
                    view.stamp_page(page)
                    # A first visit to a retained root lacks a prior local window.
                    # The current native transcript can still be read and drawn.
                    if read_revision and gaps <= {"native_window_unavailable", PRIOR_NATIVE_COVERAGE_UNVERIFIED}:
                        page["read_revision"] = read_revision
                    if gaps:
                        page["gaps"] = sorted(gaps)
                    page["scroll_protocol"] = _SCROLL_PROTOCOL
                    if len(_response_json(page).encode()) > PROMPT_RESPONSE_LIMIT - 256:
                        return {"state": "oversize"}
                    return self._stamp_composer(view.snapshot(page, since, delta))
            if seek is not None:
                head = ""
                if not seek.get("continuation") and not seek.get("cancel"):
                    history = self.conversation.history
                    mixed = self.provider.connected and not self.parked and history is not None and not history.uses_app_timeline()
                    head, _ = await view.head(read, thread, reconcile=not mixed)
                page = await view.seek(read, seek, account, thread, head=head)
            else:
                page = await view.page(read, cursor, account)
            if self.provider.thread_id != thread:
                return {"state": "changed"}
            if view.cut_pending:
                return {"state": "unavailable"}
            controls = self._review_controls()
            page.update(controls, activity=controls["state"], state="page", scroll_protocol=_SCROLL_PROTOCOL)
            page["model"] = self.provider.model
            view.stamp_page(page)
            if len(_response_json(page).encode()) > PROMPT_RESPONSE_LIMIT:
                return {"state": "oversize"}
            return page
        except SessionMismatch:
            return {"state": "unavailable" if work_id else "changed"}
        except WindowExpired:
            return {"state": "expired"}
        except SeekBusy:
            return {"state": "busy"}
        except ValueError:
            return {"state": "invalid"}
        except (AgentRuntimeError, AgentRuntimeDefect, CodexAppServerResponseError, OSError):
            return {"state": "unavailable"}

    async def _work_view_page(
        self,
        work_id: str,
        account: str,
        thread: str,
        latest: bool,
        cursor: str,
        seek: dict[str, Any] | None,
        since: str,
        delta: bool,
    ) -> dict[str, Any]:
        queued = self.inputs.entries.get(work_id)
        if queued is not None and queued.get("queued"):
            if not latest or queued["state"] != "queued":
                return {"state": "unavailable"}
            # Fetch the whole draft on selection. Ordinary status pages stay small.
            details = await _queue_edit.describe(self, queued)
            if queued["state"] != "queued":
                return {"state": "unavailable"}
            return {
                "state": "page",
                "work_id": work_id,
                "thread": thread,
                "epoch": self.editor.epoch,
                "revision": _queue_edit.revision(queued),
                "queue_upload": queued.get("attachment_input", {}).get("upload_id", work_id),
                "blocks": [],
                "queued_message": {
                    "text": queued["queue_text"],
                    "digest": _queue_edit.revision(queued),
                    **details,
                },
            }
        kind = next((row["kind"] for row in self.provider.work() if row["id"] == work_id), "")
        inspect_work = getattr(self.provider, "work_inspection", None)
        dashboard = kind in ("workflow", "phase") and inspect_work is not None
        from ._worker_codex import CodexWorker

        # A cold Codex child may not yet be in the live work inventory. Its
        # selected pager must establish native ancestry before reading any row.
        cold_child = not kind and isinstance(self.provider, CodexWorker) and _valid_uuid(work_id)
        if not self.provider.connected or (
            (not dashboard and not cold_child and kind not in ("agent", "child", "subagent"))
            or (dashboard and not latest)
        ):
            return {"state": "unavailable"}
        if work_id not in self.work_views:
            self.work_views[work_id] = ReviewView()
            if len(self.work_views) > 8:
                self.work_views.popitem(last=False)
        self.work_views.move_to_end(work_id)
        view = self.work_views[work_id]

        async def read(native: str, direction: str) -> dict[str, Any]:
            return await self._archive_page(native, direction, thread, work_id)

        view.pin(account, thread)
        async with view.lock:
            if dashboard and inspect_work is not None:
                epoch = self.editor.epoch
                try:
                    inspection = await inspect_work(work_id)
                except (OSError, ValueError, SessionMismatch):
                    return {"state": "unavailable"}
                if epoch != self.editor.epoch or thread != self.provider.thread_id:
                    return {"state": "changed"}
                page = {
                    "state": "page",
                    "thread": thread,
                    "work_id": work_id,
                    "epoch": epoch,
                    "blocks": [],
                    "work_inspection": inspection,
                }
                return view.snapshot(page, since, delta)
            if seek is not None:
                page = await view.seek(read, seek, account, thread)
            else:
                page = await view.page(read, cursor, account)
            page.update(
                state="page", thread=thread, work_id=work_id, epoch=self.editor.epoch,
                scroll_protocol=_SCROLL_PROTOCOL,
            )
            return view.snapshot(page, since, delta) if latest else page

    async def _read_input_history(self, path: Path, query: str, scope: str) -> dict[str, Any]:
        provider = self.provider.attachment_provider
        workspace = getattr(self.provider, "review_workspace", None)
        if scope and provider != "Claude":
            return {"state": "unavailable"}
        target = None
        if scope == "session":
            target = "sessionId", self.provider.thread_id
        elif scope == "project":
            if not isinstance(workspace, str) or not workspace:
                return {"state": "unavailable"}
            target = "project", workspace
        recent: list[TimedInput] = []
        partial = False
        try:
            async with asyncio.timeout(1.75):
                threads, partial = await asyncio.to_thread(
                    read_admissions,
                    self.results,
                    self.input_account,
                    self.provider.thread_id if scope == "session" else None,
                )
                if threads and self.parked and provider == "Codex":
                    partial = True
                elif threads:
                    recent, limited = await native_controls.require(self.provider, native_controls.InputHistory).prior_inputs(
                        path.parent,
                        self.input_account,
                        threads,
                        workspace if scope == "project" else None,
                    )
                    partial |= limited
        except (
            AgentRuntimeError,
            AgentRuntimeDefect,
            CodexAppServerResponseError,
            OSError,
            TimeoutError,
            ValueError,
        ):
            partial = True
        try:
            matches = await asyncio.to_thread(
                read_history, path, provider, query, target, recent, partial
            )
        except OSError:
            return {"state": "unavailable"}
        if (
            not self.can_receive
            or self.retiring
            or self.closed.is_set()
            or scope == "project"
            and workspace != getattr(self.provider, "review_workspace", None)
        ):
            return {"state": "changed"}
        return {
            "state": "ready",
            "thread": self.provider.thread_id,
            "epoch": self.editor.epoch,
            **matches,
        }

    def _review_focus(self, request: dict[str, Any]) -> dict[str, str]:
        from ._worker_codex import CodexWorker

        viewer, sequence, focus = (request.get(key) for key in ("viewer", "sequence", "focus"))
        epoch = request.get("epoch")
        if (
            request.keys()
            != {"op", "session_protocol", "thread", "epoch", "viewer", "sequence", "focus"}
            or request["session_protocol"] != _SESSION_PROTOCOL
            or not _valid_uuid(request["thread"])
            or not isinstance(epoch, str)
            or not _valid_uuid(epoch)
            or not isinstance(viewer, str)
            or not _valid_uuid(viewer)
            or type(sequence) is not int
            or not 0 <= sequence < 2**53
            or focus not in ("focused", "blurred", "closed")
        ):
            return {"state": "invalid"}
        if request["thread"] != self.provider.thread_id or epoch != self.editor.epoch:
            return {"state": "changed"}
        if self.retiring or self.closed.is_set() or not isinstance(self.provider, CodexWorker):
            return {"state": "unavailable"}
        return {"state": self.provider.recap_focus(viewer, sequence, focus)}

    async def _delegation_parent(self, *, worktree: bool) -> dict[str, Any]:
        workspace = self.provider.review_workspace
        parent: dict[str, Any] = {
            "epoch": self.editor.epoch,
            "thread": self.provider.thread_id,
            "current_root": self.provider.root_id,
            "workspace": workspace,
            "additional_directories": self.additional_directories,
            "session_protocol": _SESSION_PROTOCOL,
            "delegation_modes": self.provider.delegation_modes() if self.provider.connected else None,
        }
        if worktree:
            if not workspace:
                return {**parent, "state": "unavailable"}
            try:
                parent["delegated_worktree"] = await asyncio.to_thread(
                    _worktrees.delegated_worktree, self.results, self.conversation.public,
                    Path(workspace),
                )
            except LaunchRefused as error:
                parent.update(state="refused", reason=error.code)
            except (OSError, ValueError, KeyError, TypeError, subprocess.SubprocessError):
                parent["state"] = "unavailable"
            if (self.retiring or self.provider.review_workspace != workspace or self.provider.root_id != parent["current_root"]
                    or self.editor.epoch != parent["epoch"]
                    or self.provider.delegation_modes() != parent["delegation_modes"]):
                return {"state": "changed"}
        return parent

    async def request(self, reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        try:
            async with asyncio.timeout(5):
                line = await reader.readline()
            request = json.loads(line)
            if not isinstance(request, dict):
                return
            if (op := request.get("op")) in ("request-answer", "request-observe"):
                if self.requests is not None and not self.closed.is_set():
                    writer.write(await self.requests.call(op, line) + b"\n")
                    await writer.drain()
                return
            response: dict[str, Any]
            # Only conversation scope is translated. Turn, item and request IDs
            # remain the provider's exact identifiers in both directions.
            app, native = self.conversation.public, self.provider.thread_id
            if request.get("op") not in ("session-close-selected", "session-close-observe"):
                if request.get("thread") == app:
                    request["thread"] = native
                elif app != native and request.get("thread") == native:
                    writer.write(b'{"state":"changed"}\n')
                    await writer.drain()
                    return
            if request.get("target_id") == app:
                request["target_id"] = native
            selection = request.get("seek")
            for anchor in (
                selection.get("parts", ())
                if isinstance(selection, dict) and isinstance(selection.get("parts"), list)
                else ()
            ):
                if (
                    isinstance(anchor, dict)
                    and isinstance(source := anchor.get("source"), dict)
                    and source.get("thread") == app
                ):
                    source["thread"] = native
            match request:
                case {"op": str(pull_tool)} if self.outputs and pull_tool in _pull_tools.TOOLS:
                    response = await self.outputs.caller_action(request)
                case {"op": "t3_worktree_handoff" | "t3_worktree_status" | "html_render" | "html_preview"} if self.outputs:
                    response = await self.outputs.caller_action(request)
                case {
                    "op": "worktree-request-confirm",
                    "session_protocol": protocol,
                    "thread": thread,
                    "epoch": epoch,
                    "id": str(ident),
                    "digest": str(digest),
                }:
                    confirmed = (
                        protocol == _SESSION_PROTOCOL
                        and thread == native
                        and epoch == self.editor.epoch
                        and self.outputs is not None
                        and self.outputs.petitions.get(ident) == digest
                    )
                    response = {"state": "confirmed" if confirmed else "changed"}
                    if confirmed and self.provider.connected:
                        response["delegation_modes"] = self.provider.delegation_modes()
                case {
                    "op": "park-side",
                    "parent": str(parent),
                    "thread": str(target),
                    "native": str(expected),
                    "account": str(account),
                    "id": str(ident),
                } if (
                    request.keys() == {"op", "parent", "thread", "native", "account", "id"}
                    and _valid_uuid(ident)
                    and self.conversation.row.get("side")
                    and self.conversation.row.get("parent") == parent
                    and target == native == expected
                    and self.input_account == account
                ):
                    response = dict(_app_lifecycle.park_side(self, ident), thread=app, id=ident)
                case {"op": "mcp-app", "session_protocol": protocol, "thread": str(target),
                      "account": str(account), "id": str(ident), "mcp_app": dict(command)} if (
                    protocol == _SESSION_PROTOCOL and target == native
                    and account == self.input_account
                ):
                    from . import _mcp_apps

                    response = await _mcp_apps.live(self, app, ident, command)
                case {"op": "workflow-output"} if self.outputs is not None:
                    response = await self.outputs.submit(request)
                case {
                    "op": "app-lifecycle",
                    "session_protocol": protocol,
                    "thread": str(thread),
                    "account": str(account),
                    "id": str(ident),
                    "lifecycle": dict(command),
                } if (
                    request.keys() - {"archive_sides", "archive_delegating", "settlement_snapshot"}
                    == {"op", "session_protocol", "thread", "account", "id", "lifecycle"}
                    and protocol == _SESSION_PROTOCOL
                    and _valid_uuid(ident)
                ):
                    history = self.conversation.history
                    if thread != native or self.input_account != account or history is None:
                        response = {"state": "changed"}
                    else:
                        response = _app_lifecycle.change(
                            history.db,
                            self.conversation.row,
                            ident,
                            command,
                            self,
                            sides=request.get("archive_sides"),
                            auto=request.get("settlement_snapshot"),
                            blocked="this conversation has running delegated tasks" if request.get("archive_delegating") else "",
                        )
                case {"op": "session-retire-status"} if request.keys() - {"interactive"} == {"op"}:
                    reason = "draining" if self.retiring else self._retirement_blocker(
                        allow_sealed_results=not self.interactive_only, interactive=request.get("interactive") is True,
                    )
                    response = {
                        "state": "blocked" if reason else "ready",
                        "thread": self.provider.thread_id,
                        "epoch": self.editor.epoch,
                        **({"reason": reason} if reason else {}),
                    }
                case {
                    "op": ("session-close-selected" | "session-close-observe") as operation,
                    "session_protocol": protocol,
                    "id": str(ident),
                    "thread": str(thread),
                    "epoch": str(epoch),
                } if (
                    protocol == _SESSION_PROTOCOL and _valid_uuid(ident) and _valid_uuid(epoch)
                    and request.keys() == {"op", "session_protocol", "id", "thread", "epoch"}
                ):
                    response = dict(await self._close_selected(
                        ident, thread, epoch, observe=operation == "session-close-observe",
                    ))
                case {
                    "op": "session-retire",
                    "session_protocol": protocol,
                    "id": str(ident),
                    "thread": str(thread),
                    "epoch": str(epoch),
                } if (
                    protocol == _SESSION_PROTOCOL
                    and _valid_uuid(ident)
                    and _valid_uuid(epoch)
                    and request.keys() - {"interactive"} == {"op", "session_protocol", "id", "thread", "epoch"}
                ):
                    response = await self._retire(ident, thread, epoch, interactive=request.get("interactive") is True)
                    if response["state"] == "retired":
                        self.closed.set()
                case {"op": "session-protocol"} if request.keys() == {"op"}:
                    response = {
                        "editor_file_clear": True,
                        "session_protocol": _SESSION_PROTOCOL,
                        "execution_backend": _EXECUTION_BACKEND,
                    }
                    if self.requests_capability is not None:
                        response.update(requests=self.requests_capability, thread=app, epoch=self.editor.epoch)
                    response["review_thread_references"] = "review-thread-references/1"
                    workspace = getattr(self.provider, "review_workspace", None)
                    if (
                        isinstance(workspace, str)
                        and 0 < len(workspace.encode()) <= 4096
                        and os.path.isabs(workspace)
                        and self.can_receive
                        and not self.closed.is_set()
                        and not self.retiring
                    ):
                        response.update(
                            workspace=workspace,
                            fresh_context="review-fresh-context/1",
                            composer_pull_requests="review-pull-requests/2",
                            composer_code_quotes="review-code-quote/1",
                            composer_goal="review-composer-goal/1",
                            thread=self.provider.thread_id,
                            epoch=self.editor.epoch,
                        )
                        if self._composer_compaction_available():
                            response["composer_compaction"] = "review-composer-compaction/1"
                    if (
                        self.input_history is not None
                        and self.can_receive
                        and not self.closed.is_set()
                        and not self.retiring
                    ):
                        response.update(
                            review_input_history=_INPUT_HISTORY_PROTOCOL,
                            linked_file="review-linked-file/1",
                            thread=self.provider.thread_id,
                            epoch=self.editor.epoch,
                        )
                    if types := self._attachment_types():
                        response.update(
                            review_attachments=_ATTACHMENTS_PROTOCOL,
                            attachment_types=types,
                            thread=self.provider.thread_id,
                            epoch=self.editor.epoch,
                        )
                case {"op": "passage-protocol"} if request.keys() == {"op"}:
                    response = {"protocol": _PASSAGE_PROTOCOL}
                case {
                    "op": "review-input-history",
                    "session_protocol": protocol,
                    "thread": str(thread),
                    "epoch": str(epoch),
                    "query": str(query),
                } if (
                    protocol == _SESSION_PROTOCOL
                    and request.keys() - {"scope"}
                    == {"op", "session_protocol", "thread", "epoch", "query"}
                    and request.get("scope", "") in ("", "project", "session")
                    and len(query.encode()) <= 4096
                    and "\0" not in query
                ):
                    response = {"state": "changed"}
                    if (
                        self.input_history is not None
                        and thread == self.provider.thread_id
                        and epoch == self.editor.epoch
                        and self.can_receive
                        and not self.retiring
                    ):
                        response = await self._read_input_history(
                            self.input_history, query, request.get("scope", "")
                        )
                case {"op": "review-focus"}:
                    response = self._review_focus(request)
                case {
                    "op": "review-thread-references",
                    "thread": str(scope),
                    "epoch": str(epoch),
                    "query": str(query),
                } if request.keys() == {"op", "thread", "epoch", "query"} and len(query) <= 200:
                    if scope != native or epoch != self.editor.epoch:
                        response = {"state": "changed"}
                    else:
                        response = {
                            "state": "ready",
                            "thread": native,
                            "epoch": epoch,
                            "environment_id": self.conversation.environment,
                            "threads": self.conversation.catalog(query),
                        }
                case {"op": "claude-memory-source", "session_protocol": protocol, "thread": str(thread),
                      "epoch": str(epoch), "account": str(account), "target_id": str(target), "arguments": dict(args),
                      "operation": ("inspect" | "prepare") as operation} if (
                    request.keys() == {"op", "session_protocol", "thread", "epoch", "account", "target_id", "arguments", "operation"}
                    and protocol == _SESSION_PROTOCOL
                ):
                    from . import _claude_memory
                    from ._worker_claude import ClaudeWorker

                    response = {"state": "changed"}
                    if (thread == target == native and self.editor.epoch == epoch and self.input_account == account
                        and not self.retiring and isinstance(self.provider, ClaudeWorker)):
                        response = await _claude_memory.prepare_editor_source(self.provider, args, create=operation == "prepare")
                    response.update(thread=app, epoch=self.editor.epoch)
                case {"op": "shell-block"}:
                    response = _shell_blocks.confirm(self, request)
                case {"op": "prompt-offer", "thread": str(thread), "epoch": str(epoch), "work_id": str(turn), "target_id": str(item)}:
                    history = self.conversation.history
                    response = {"state": "changed"}
                    if history and _prompt_edit.same_visit(self, history, thread, epoch):
                        selected = await _prompt_edit.offer(self, history, turn, item, {})
                        if _prompt_edit.same_visit(self, history, thread, epoch):
                            response = {
                                "state": "ready", "thread": history.native, "epoch": self.editor.epoch,
                                "prompt": {"turn": turn, "item": item},
                                "prompt_edit": selected[0] if selected else None,
                                "prompt_checkout": selected[1] if selected else "",
                            }
                case {"op": "delegation-parent" | "delegation-parent-worktree"} if request.keys() == {"op"} and not self.retiring:
                    response = await self._delegation_parent(worktree=request["op"] == "delegation-parent-worktree")
                case {"op": "usage-limit-due", "session_protocol": protocol, "thread": thread,
                      "epoch": epoch, "id": str(ident), "digest": str(digest)} if (
                    request.keys() == {"op", "session_protocol", "thread", "epoch", "id", "digest"} and
                    protocol == _SESSION_PROTOCOL and thread == native and epoch == self.editor.epoch
                    and _valid_uuid(ident) and _valid_digest(digest)
                ):
                    response = await _usage_recovery.dispatch_due(self, ident, digest)
                case {"op": "lifecycle-birth"} if request.keys() == {"op"}:
                    response = {
                        "session_protocol": _SESSION_PROTOCOL,
                        "generation": self.conversation.launch_id,
                        "provider": self.conversation.scope["provider"],
                        "native_thread": native,
                        "thread": self.conversation.public,
                        "account": self.input_account,
                        "epoch": self.editor.epoch,
                        "ready": bool(self.provider.connected and not self.retiring and not self.closed.is_set()),
                    }
                case {
                    "op": "review-composer", "session_protocol": protocol,
                    "thread": str(thread), "epoch": str(epoch), "account": str(account),
                } if (
                    request.keys() == {"op", "session_protocol", "thread", "epoch", "account"}
                    and protocol == _SESSION_PROTOCOL
                    and _valid_uuid(thread) and _valid_uuid(epoch) and _valid_digest(account)
                ):
                    if thread != native or epoch != self.editor.epoch or account != self.input_account:
                        response = {"state": "changed"}
                    elif self.parked or self.retiring or self.closed.is_set() or self.view.cut_pending or not self.can_receive:
                        response = {"state": "unavailable"}
                    else:
                        response = self._stamp_composer(self._page_controls(self._review_controls(), account, "ready"))
                case {"op": "review-controls"} if request.keys() == {"op"}:
                    if self._unbound_queue():
                        self._wake_queue()
                    await self.claude_context_sample()
                    response = self._review_controls()
                    response.update(await self.provider.fork_point())
                case {"op": "orchestration-attention"} if request.keys() == {"op"}:
                    response = self._review_controls()
                case {"op": "status", "status_budget_ms": int(budget_ms)} if (
                    request.keys() == {"op", "status_budget_ms"}
                    and type(budget_ms) is int and budget_ms >= 0
                ):
                    response = await self._inventory_status(budget_ms)
                case {"op": "status"} if request.keys() == {"op"}:
                    response = self._status()
                    if "pending_interaction" in response:
                        response.update(thread=app, epoch=self.editor.epoch)
                case {
                    "op": ("managed-editor" | "managed-editor-receipt") as operation,
                    "edit_id": str(edit_id),
                    "thread": str(thread),
                    "epoch": str(epoch),
                    "edit": {
                        "editor": str(),
                        "expectedRevision": int(),
                        "start": int(),
                        "end": int(),
                        "segments": list(),
                        "caret": int(),
                    } as edit,
                } if (
                    request.get("session_protocol") == _SESSION_PROTOCOL
                    and _valid_uuid(edit_id)
                    and _valid_uuid(epoch)
                ):
                    if thread != self.provider.thread_id or self.retiring:
                        response = {"state": "changed"}
                    elif operation == "managed-editor-receipt":
                        response = self.editor.edit_receipt(edit_id, epoch, edit) or {
                            "state": "absent", "editor": self.editor.snapshot()
                        }
                    else:
                        try:
                            response = self.editor.edit(edit_id, epoch, edit)
                        except EditorTooLarge:
                            response = {"state": "oversize"}
                        except ValueError:
                            response = {"state": "invalid"}
                    if editor := response.get("editor"):
                        self._stamp_editor(editor)
                case {
                    "op": "managed-pending",
                    "action_id": str(action),
                    "thread": str(thread),
                } if _valid_uuid(action):
                    if thread != self.provider.thread_id:
                        response = {"state": "changed"}
                    elif pending := self.editor.pending(action):
                        response = {
                            "state": "pending",
                            "epoch": self.editor.epoch,
                            "editor": self.editor.snapshot(),
                            "mode": pending["mode"],
                            "observed_root": pending["root"],
                            "editor_revision": pending["revision"],
                        }
                    else:
                        response = {"state": "missing"}
                case {
                    "op": "managed-pending-cancel",
                    "action_id": str(action),
                    "thread": str(thread),
                    "epoch": str(epoch),
                    "editor_revision": int(revision),
                } if request.get("session_protocol") == _SESSION_PROTOCOL and _valid_uuid(action):
                    pending = self.editor.pending(action)
                    if (
                        thread != self.provider.thread_id
                        or epoch != self.editor.epoch
                        or pending is None
                        or pending["claimed"]
                        or revision != pending["revision"]
                    ):
                        response = {"state": "changed"}
                    else:
                        self.editor.abandon_pending(action)
                        response = {"state": "cancelled"}
                case {
                    "op": "interaction-receipt", "action_id": str(action), "interaction_id": str(interaction),
                    "thread": str(thread), "epoch": str(epoch), "session_protocol": protocol
                } if (
                    protocol == _SESSION_PROTOCOL and _valid_uuid(action) and _valid_uuid(interaction)
                    and _valid_uuid(epoch) and len(request) == 6
                ):
                    entry = self.inputs.entries.get(action)
                    if not entry:
                        response = {"state": "missing"}
                    elif (
                        thread != native or entry.get("interaction_id") != interaction
                        or entry.get("epoch") != epoch or entry.get("thread") != app
                    ):
                        response = {"state": "changed"}
                    else:
                        response = self.inputs.receipt(entry)
                case {
                    "op": "interaction-answer" | "interaction-answer-observe",
                    "action_id": str(answer_action),
                    "interaction_id": str(interaction),
                    "thread": str(thread),
                    "epoch": str(epoch),
                    "answer": str(answer),
                } if (
                    _valid_uuid(interaction)
                    and _valid_uuid(answer_action)
                    and request.get("session_protocol") == _SESSION_PROTOCOL
                ):
                    note = request.get("note", "")
                    if (
                        request.keys()
                        - {
                            "op",
                            "session_protocol",
                            "action_id",
                            "interaction_id",
                            "thread",
                            "epoch",
                            "answer",
                            "note",
                            "attachments",
                            "interactive",
                        }
                        or not isinstance(note, str)
                        or len(answer.encode()) + len(note.encode()) > BRIEF_BYTES
                        or "\0" in answer
                        or "\0" in note
                    ):
                        response = {"state": "invalid"}
                    elif self.interactive_only and request["op"] == "interaction-answer" and request.get("interactive") is not True:
                        response = {"state": "unavailable"}
                    else:
                        request.pop("interactive", None)
                        if not note:
                            request.pop("note", None)
                        prompt = next(
                            (
                                item
                                for item in self.session.pending_interactions
                                if item["id"] == interaction
                            ),
                            None,
                        )
                        bound = self._journal_request(request)

                        def deliver_answer() -> str:
                            text = answer
                            if "attachments" in bound:
                                if (
                                    prompt is None
                                    or not prompt.get("allows_attachments")
                                    or prompt.get("answer_unavailable_reason")
                                    or note
                                ):
                                    return "invalid"
                                try:
                                    text = attached_answer(self.results, self.socket_name, bound)
                                except (KeyError, OSError, TypeError, ValueError):
                                    return "invalid"
                            state = self.session.answer(interaction, text, note)
                            if state != "recorded" and "attachments" in bound:
                                shutil.rmtree(
                                    self.results.parent / "review-passages" / "question-files"
                                    / bound["thread"] / bound["action_id"]
                                )
                            return state

                        response = self.inputs.answer(
                            bound,
                            prompt,
                            deliver_answer,
                            file_source=self.session.question_file_source(interaction),
                        )
                case {"op": "review-models", "thread": str(thread)} if request.keys() == {
                    "op",
                    "thread",
                }:
                    if thread != self.provider.thread_id or not self.provider.connected:
                        response = {"state": "changed"}
                    else:
                        try:
                            async with asyncio.timeout(3):
                                models = await native_controls.require(self.provider, native_controls.ModelSelection).models()
                        except (
                            AgentRuntimeError,
                            AgentRuntimeDefect,
                            OSError,
                            TimeoutError,
                            CodexAppServerResponseError,
                        ):
                            response = {"state": "unavailable"}
                        else:
                            response = {"state": "ready", "thread": thread, "models": models}
                case {"op": "review-destination", "thread": str(thread)} if request.keys() == {
                    "op",
                    "thread",
                }:
                    if thread != self.provider.thread_id or not self.provider.connected:
                        response = {"state": "changed"}
                    else:
                        try:
                            settings = await self.provider.capture_settings()
                        except (AgentRuntimeError, AgentRuntimeDefect, OSError):
                            response = {"state": "unavailable"}
                        else:
                            response = {
                                "state": "ready",
                                "thread": thread,
                                "model": settings["model"],
                                "effort": settings.get("effort"),
                                "workspace": getattr(self.provider, "review_workspace", None),
                                "requested_model": self.requested_model,
                                "model_confirmed": (
                                    not self.requested_model
                                    or self.requested_model == settings["model"]
                                    or settings.get("model_aliases", {}).get(self.requested_model)
                                    == settings["model"]
                                ),
                            }
                case {
                    "op": "review-action",
                    "session_protocol": protocol,
                    "action_id": str(action),
                    "digest": str(digest),
                    "epoch": str(epoch),
                    "thread": str(thread),
                    "operation": str(operation),
                } if (
                    protocol == _SESSION_PROTOCOL
                    and _valid_uuid(action)
                    and _valid_uuid(epoch)
                    and _valid_digest(digest)
                    and thread
                    and operation
                    and isinstance(request.get("target_id", ""), str)
                    and ("verified_thread_references" not in request or operation == "queue.edit" and isinstance(request["verified_thread_references"], list))
                    and ("verified_checkout" not in request or operation == "message.edit" and isinstance(request["verified_checkout"], str))
                    and ("orchestration_stop" not in request or request["orchestration_stop"] is True
                         and operation in ("queue.remove", "work.stop", "session.interrupt"))
                    and isinstance(request.get("arguments", {}), dict)
                    and not request.keys()
                    - {
                        "op",
                        "session_protocol",
                        "action_id",
                        "digest",
                        "epoch",
                        "thread",
                        "operation",
                        "target_id",
                        "verified_checkout",
                        "verified_thread_references",
                        "orchestration_stop",
                        "arguments",
                    }
                ):
                    response = await self._review_action(request)
                case {"op": "review-input"} if _valid_review_input(request, app):
                    response = await self._review_input(request)
                case {
                    "op": "review-receipt",
                    "action_id": str(action),
                    "thread": str(thread),
                } if _valid_uuid(action):
                    entry = self.inputs.entries.get(action)
                    if entry is None:
                        response = {"state": "missing"}
                    elif entry["thread"] != app or thread != native:
                        response = {"state": "refused", "reason": "target_changed"}
                    else:
                        await self._observe_binding(action)
                        self._track_result(action)
                        response = self.inputs.receipt(entry)
                case {
                    "op": "feedback-save",
                    "session_protocol": protocol,
                    "account": str(account),
                    "thread": str(thread),
                    "epoch": str(epoch),
                    "report": str(report),
                    "include_logs": bool(include_logs),
                } if request.keys() == {
                    "op",
                    "session_protocol",
                    "account",
                    "thread",
                    "epoch",
                    "report",
                    "include_logs",
                }:
                    if (
                        protocol != _SESSION_PROTOCOL
                        or not _valid_digest(account)
                        or not _valid_uuid(thread)
                        or not _valid_uuid(epoch)
                        or len(report.encode()) > BRIEF_BYTES
                        or "\0" in report
                    ):
                        response = {"state": "invalid"}
                    else:
                        from ._worker_feedback import stream_feedback

                        feedback = await stream_feedback(
                            self, writer, account, thread, epoch, report, include_logs
                        )
                        if feedback is None:
                            return
                        response = feedback
                case {"op": "review_page", "account": str(account)} if account:
                    reading = asyncio.create_task(self._view_page(request, account))
                    disconnect = asyncio.create_task(reader.read(1))
                    try:
                        await asyncio.wait(
                            (reading, disconnect), return_when=asyncio.FIRST_COMPLETED
                        )
                        if disconnect.done():
                            return
                        response = reading.result()
                        if response["state"] == "page":
                            from ._review_items import projection_version

                            response["history_projection"] = projection_version(self.conversation.scope["provider"])
                            response["execution_backend"] = _EXECUTION_BACKEND
                    finally:
                        reading.cancel()
                        disconnect.cancel()
                        await asyncio.gather(reading, disconnect, return_exceptions=True)
                case {"op": "review_history", "thread": str()} if not request.keys() - {
                    "op",
                    "cursor",
                    "thread",
                }:
                    thread = self.provider.thread_id
                    if request.get("thread", thread) != thread:
                        response = {"state": "changed"}
                    else:
                        try:
                            response = await bounded_page(
                                self.provider.page, request.get("cursor", "")
                            )
                            response["thread"] = thread
                            if len(json.dumps(response, ensure_ascii=False).encode()) > 1024 * 1024:
                                response = {"state": "oversize"}
                        except SessionMismatch:
                            response = {"state": "changed"}
                        except (
                            AgentRuntimeError,
                            AgentRuntimeDefect,
                            CodexAppServerResponseError,
                            ValueError,
                            OSError,
                        ):
                            response = {"state": "unavailable"}
                case _:
                    return
            if response.get("thread") == native:
                response["thread"] = app
            if "blocks" in response:
                rows = await _prompt_edit.describe(self, response["blocks"], native, response.get("epoch"))
                rows = await _shell_blocks.describe(self, rows, native, response.get("epoch"))
                response["blocks"] = [
                    {**block, "source": {**block["source"], "thread": app}}
                    if block.get("source", {}).get("thread") == native
                    else block
                    for block in rows
                ]
            for offer in response.get("available_actions", ()):
                if offer.get("target") == native:
                    offer["target"] = app
            if isinstance(match := response.get("citation"), dict):
                for anchor in match.get("parts", ()):
                    if anchor.get("source", {}).get("thread") == native:
                        anchor["source"] = {**anchor["source"], "thread": app}
            encoded = _response_json(response, compact=request["op"] == "status")
            writer.write(encoded.encode("utf-8") + b"\n")
            await writer.drain()
        except (ValueError, TimeoutError, OSError):
            return
        finally:
            writer.close()
            try:
                await writer.wait_closed()
            except OSError:
                pass


def _response_json(response: dict[str, Any], *, compact: bool = False) -> str:
    separators = (",", ":") if compact else None
    awaiting = response.get("awaiting")
    if awaiting is None:
        return json.dumps(response, ensure_ascii=False, separators=separators)
    # Preserve the exact numeric tokens in operation input when embedding the canonical carrier.
    encoded = json.dumps(
        {key: value for key, value in response.items() if key != "awaiting"},
        ensure_ascii=False, separators=separators,
    )
    return encoded[:-1] + ',"awaiting":' + awaiting + "}"


def _valid_digest(value: Any) -> bool:
    return (
        isinstance(value, str) and len(value) == 64 and all(c in "0123456789abcdef" for c in value)
    )


def _valid_uuid(value: str) -> bool:
    try:
        return value == str(UUID(value))
    except (ValueError, TypeError, AttributeError):
        return False


def _seal(path: Path, outcome: Outcome, entry: dict[str, Any]) -> None:
    answer = outcome.answer.encode("utf-8")
    header = {
        "state": outcome.state,
        "length": len(answer),
        "sha256": hashlib.sha256(answer).hexdigest(),
        **({"reason": outcome.reason} if outcome.reason else {}),
    }
    header.update(
        {k: entry[k] for k in ("action_id", "thread", "epoch", "actual_root", "accepted_item")}
    )
    if "dispatch_epoch" in entry:
        header["epoch"] = entry["dispatch_epoch"]
    header["digest"] = entry["request_digest"]
    replace_file(path, json.dumps(header, separators=(",", ":")).encode() + b"\n", answer, exclusive=True)


def _launch_refusal(
    options: argparse.Namespace, resume: bool, grants: frozenset[str]
) -> str | None:
    if ("resume" if resume else "session.start") not in grants:
        return "resume_unverified" if resume else "launch_unverified"
    if options.add_dir and "session.add_dirs" not in grants:
        return "additional_directories_unverified"
    if options.worktree and resume:
        return "worktree_unverified"
    return None


def _check_additional_directories(options: argparse.Namespace) -> str | None:
    roots = options.add_dir
    try:
        if len(set(roots)) != len(roots) or any(
            not path.is_absolute() or path.resolve(strict=True) != path or not path.is_dir()
            for path in roots
        ):
            return "additional_directory_invalid"
    except (OSError, RuntimeError, ValueError):
        return "additional_directory_invalid"
    if options.provider == "claude" and roots and not options.trust_additional_dirs:
        from ._claude_trust import workspace_trusted

        if not all(workspace_trusted(path) for path in roots):
            return "additional_directory_trust_required"
    return None


async def _run(options: argparse.Namespace, owner_fd: int) -> None:
    async with AsyncExitStack() as resources:
        await _run_session(options, owner_fd, resources)


async def _run_session(options: argparse.Namespace, owner_fd: int, resources: AsyncExitStack) -> None:
    from ._app_history import AppHistory

    state = options.results / f"managed-{options.socket.name}.json"
    retired = options.results / f"managed-{options.socket.name}.retired.json"
    saved_state = json.loads(state.read_bytes()) if state.exists() else {}
    closing = saved_state.get("closing", {})
    if closing.get("state") in ("pending", "unresolved"):
        # A completed proof can survive a crash before the worker copied it
        # back to the input journal. Repair only under this socket's lease.
        ident = closing.get("id", "")
        if not _valid_uuid(ident):
            raise LaunchRefused("retirement_unconfirmed")
        path = options.results / f"managed-{options.socket.name}.close-{ident}.json"
        try:
            proof = json.loads(path.read_bytes())
        except (OSError, ValueError):
            raise LaunchRefused("retirement_unconfirmed") from None
        if (
            not isinstance(proof, dict)
            or proof.get("state") not in ("closed", "refused")
            or any(proof.get(field) != closing.get(field) for field in ("id", "thread", "epoch"))
        ):
            raise LaunchRefused("retirement_unconfirmed")
        saved_state["closing"] = proof
        replace_file(state, json.dumps(saved_state).encode())
    if (
        retired.exists()
        and json.loads(retired.read_bytes())["state"] in ("draining", "unknown")
        or any(
            attempt["state"] in ("draining", "unknown")
            for attempt in saved_state.get("retirements", {}).values()
        )
    ):
        raise LaunchRefused("retirement_unconfirmed")
    saved = saved_state.get("nativeThread", "")
    if saved_state and not saved:
        raise LaunchRefused("conversation_changed")
    requested = os.environ.get("SKID_RESUME_THREAD", "")
    command = options.executable or shutil.which("agy" if options.provider == "antigravity" else options.provider)
    if not command:
        raise FileNotFoundError
    from ._worker_qualification import qualification_checker

    executable = Path(command).resolve(strict=True)
    subscriber = None
    if options.provider == "antigravity":
        from ._worker_qualification import AntigravityQualification

        subscriber = AntigravityQualification.for_launch(executable, options.agy_account, options.agy_active)
        if not subscriber:
            raise LaunchRefused("subscriber_unverified")
        check_operations = subscriber.operations
    else:
        check_operations = qualification_checker(executable, options.provider, options)
    qualified = check_operations(None)
    if refusal := _launch_refusal(options, bool(requested or saved), qualified):
        raise LaunchRefused(refusal)
    if refusal := _check_additional_directories(options):
        raise LaunchRefused(refusal)
    session_home = bool(options.home_trust_launch) and (
        _valid_uuid(options.home_trust_launch)
        and options.home_trust_launch == os.environ.get("SKID_LAUNCH_ID")
    )
    if options.provider == "claude":
        from ._claude_trust import workspace_trusted

        if not workspace_trusted(Path.cwd(), session_home=session_home):
            raise LaunchRefused("workspace_trust_required")
    from ._question_history import QuestionFiles
    from ._retained_conversations import scope

    selector = "CODEX_HOME" if options.provider == "codex" else "CLAUDE_CONFIG_DIR"
    profile_home = Path(os.environ.get(selector, str(Path.home() / ("." + options.provider))))
    try:
        if subscriber:
            profile_home = Path.home() / ".gemini"
            account = subscriber.account or scope("Antigravity", profile_home)
        else:
            account = scope(options.provider.title(), profile_home)
        question_files = QuestionFiles(options.results, account, options.socket.name)
    except (AgentRuntimeError, OSError):
        raise LaunchRefused("retained_selection_changed") from None
    if options.birth_permit and os.environ.get("SKID_BIRTH_ACCOUNT") != account:
        raise LaunchRefused("reserved_account_changed")
    cwd = Path.cwd()
    source_cwd = cwd
    generation = os.environ.get("SKID_LAUNCH_ID", "")
    environment = os.environ.get("SKID_MANAGED_ENVIRONMENT", "")
    profile = os.environ.get("SKID_MANAGED_PROFILE", "")
    retained = os.environ.get("SKID_RETAINED_ACCOUNT", "")
    fork_native = ""
    if retained and (
        retained != account or not _valid_uuid(requested or options.fork_from or "")
    ):
        raise LaunchRefused("retained_selection_changed")
    if options.fork_from:
        if not retained:
            raise LaunchRefused("retained_selection_changed")
        try:
            parent = find_conversation(
                options.results,
                environment,
                options.fork_from,
                provider=options.provider,
                account=account,
            )
        except (ValueError, KeyError):
            raise LaunchRefused("retained_selection_changed") from None
        if parent and Path(parent["cwd"]).resolve() != cwd:
            raise LaunchRefused("retained_selection_changed")
        fork_native = parent["native"] if parent else options.fork_from
    if not (_valid_uuid(generation) and environment and profile):
        raise LaunchRefused("invalid_launch_id")
    mapped: list[Path] = []
    if options.worktree:
        cwd = await _worktrees.prepare(
            options.results,
            options.socket.name,
            generation,
            cwd,
            fork_from=options.fork_from or "",
            repositories=options.worktree_repo,
            branch=options.worktree_branch,
            base_ref=options.worktree_base_ref,
            require_git_project=options.require_git_project,
            require_delegation=options.worktree == "delegated",
            provider=options.provider,
            account=account,
        )
        try:
            mapped = _worktrees.external_roots(
                options.results, options.socket.name, generation, check_trust=options.provider == "claude"
            )
        except LaunchRefused:
            _worktrees.discard(options.results, options.socket.name, generation)
            raise
        os.chdir(cwd)
    archive = os.environ.get("SKID_RESTORE_ARCHIVE", "")
    restore_app = archive in ("app", "both")
    restore_native = archive in ("1", "both")
    if archive and (
        archive not in ("1", "app", "both")
        or not requested
        or restore_native
        and (options.provider != "codex" or "thread.restore" not in qualified)
    ):
        raise LaunchRefused("restore_unverified")
    try:
        binding = ConversationBinding(
            options.results,
            options.socket.name,
            environment,
            options.provider,
            account,
            profile,
            str(cwd),
            generation,
        )
        resume = binding.resolve(requested or saved or None, restore_app=restore_app) or ""
        if options.birth_permit and (
            binding.public != os.environ.get("SKID_BIRTH_PUBLIC")
            or resume != os.environ.get("SKID_BIRTH_NATIVE", "")
        ):
            raise LaunchRefused("reserved_conversation_changed")
        if saved and resume != saved:
            replacements, _ = AppHistory.context_visits(options.results, binding.public)
            if replacements.get(saved) != resume:
                raise ValueError("native thread changed")
            saved_state["nativeThread"] = resume
            replace_file(state, json.dumps(saved_state).encode())
        if options.fork_from:
            binding.parent = options.fork_from
    except (OSError, ValueError, KeyError):
        raise LaunchRefused("conversation_changed") from None
    if binding.worktree_source is not None:
        mapped = _worktrees.external_roots(
            options.results, options.socket.name, generation, check_trust=options.provider == "claude"
        )
    elif not options.worktree:
        mapped = (
            _worktrees.attached_roots(
                options.results, binding.public, cwd, check_trust=options.provider == "claude"
            ) if requested or saved or binding.switch else []
        )
    explicit_add_dirs = tuple(options.add_dir)
    if mapped:
        # The host owns these checkouts. Both adapters verify the native workspace
        # roots before binding the conversation, including user-supplied directories.
        options.add_dir = list(dict.fromkeys([*options.add_dir, *mapped]))
        # Checkpoints keep explicit launch options. Mapped roots are reconstructed
        # from the verified checkout manifest at the receiving writer.
    replace_empty = False
    selection: dict[str, str] = {}
    if (
        resume and binding.row and not options.fork_from
        and binding.worktree_source is None and not restore_native
    ):
        from ._retained_conversations import native_absent

        eligible = AppHistory.empty_visit(options.results, binding.row)
        replacements, _ = AppHistory.context_visits(options.results, binding.public)
        if options.provider != "antigravity" and (eligible or resume in replacements.values()):
            try:
                replace_empty = await native_absent(
                    executable, options.provider, profile_home, account, resume
                )
            except (AgentRuntimeError, AgentRuntimeDefect, CodexAppServerResponseError, OSError):
                raise LaunchRefused("retained_selection_changed") from None
        if replace_empty:
            if options.birth_permit:
                raise LaunchRefused("reserved_native_conversation_missing")
            if not eligible:
                raise LaunchRefused("native_conversation_missing")
            if "session.start" not in qualified:
                raise LaunchRefused("launch_unverified")
            if options.provider == "codex":
                selection = AppHistory.empty_settings(options.results, binding.row)
                required = {"approval_policy", "sandbox", "permission_profile", "approvals_reviewer"}
                if not required.issubset(selection):
                    raise LaunchRefused("native_session_settings_unavailable")
            resume = ""
    stopping = asyncio.Event()
    loop = asyncio.get_running_loop()
    for signum in (signal.SIGHUP, signal.SIGTERM):
        loop.add_signal_handler(signum, stopping.set)
    requests = await resources.enter_async_context(Requests.open(
        options.results, binding.public, options.socket.name,
        changed=lambda: worker._requests_changed(), sent=lambda owner, answer: worker._request_sent(owner, answer),
        stop=stopping, replace_file=replace_file, request_files=request_files,
    ))
    worker = Worker(
        options.results,
        requested_model=options.model or "",
        additional_directories=tuple(map(str, options.add_dir)),
        interactive_only=options.agy_active,
        requests=requests,
    )
    worker.input_account = account
    worker.session.question_files = question_files
    worker.conversation = binding
    if not subscriber:
        worker.input_history = profile_home.resolve() / "history.jsonl"
    worker.outputs = WorkflowOutput(options.socket, worker)
    worker.check_operations = check_operations
    def bind_native_view(native: str) -> None:
        worker.session.review_view.bind_session_window(
            options.results, options.socket, environment, binding.public,
            options.provider, worker.input_account, native, resumed=native == resume,
        )

    worker.session.bind_native_view = bind_native_view
    if resume:
        bind_native_view(resume)
    initial_delegation = False
    delegated_modes = {}
    if options.results and binding.public == binding.launch_id:
        try:
            delegated_modes = json.loads(
                (options.results / f"delegation-{binding.public}.json").read_text()
            )["modes"]
        except FileNotFoundError:
            pass

    async def bind_initial(provider: Provider) -> None:
        if provider.review_workspace != str(cwd):
            raise SessionMismatch("provider opened a different workspace")
        try:
            app = binding.bind(provider.thread_id, replace_empty=replace_empty)
            if replace_empty and saved_state:
                saved_state["nativeThread"] = provider.thread_id
                replace_file(state, json.dumps(saved_state).encode())
        except ValueError as error:
            raise SessionMismatch("provider opened a different conversation") from error
        assert binding.history is not None
        if initial_delegation:
            effective = provider.delegation_modes()
            ranks = PERMISSION_LEVELS
            if (not effective or effective["permission"] not in ranks
                    or ranks.index(effective["permission"]) > ranks.index(delegated_modes["permission"])
                    or delegated_modes["interaction"] == "plan" and effective["interaction"] != "plan"):
                raise LaunchRefused("delegated_modes_unconfirmed")
            binding.history.inherit_modes(effective)
        await binding.history.import_native(
            provider.page, adopted=bool(resume or options.fork_from or binding.parent)
        )
        if restore_app:
            restored = _app_lifecycle.change(
                binding.history.db, binding.row, generation, {"operation": "restore"}
            )
            if restored["state"] != "applied":
                raise SessionMismatch("app archive restore changed")
        worker.view.history = binding.history
        if options.worktree or binding.worktree_source is not None:
            _worktrees.bind(
                options.results, options.socket.name, generation, cwd, app, provider.thread_id
            )

        worker.checkout_record = _worktrees.attached_record(options.results, app, cwd)
        worker.additional_directories = tuple(map(str, options.add_dir))

    empty_claude = ""

    @asynccontextmanager
    async def open_provider(initial: bool, selection: dict[str, str]) -> AsyncIterator[Provider]:
        nonlocal initial_delegation
        if worker.checkout_record:
            mapped_roots = _worktrees.attached_roots(
                options.results, binding.public, cwd, check_trust=options.provider == "claude"
            )
            options.add_dir = list(dict.fromkeys([*explicit_add_dirs, *mapped_roots]))
        model = selection.get("model") or options.model
        effort = selection.get("effort") or options.effort
        initial_fork = fork_native if initial else ""
        saved_modes = AppHistory.saved_modes(
            options.results,
            binding.public,
            binding.environment,
            options.provider,
            worker.input_account,
            binding.row.get("native") or resume,
        )
        # A delegated first turn inherits the exact parent launch modes. Subsequent
        # explicit human choices in this writable app thread have their own history.
        initial_delegation = bool(delegated_modes and not saved_modes)
        if initial_delegation:
            saved_modes = delegated_modes
        new_thread_permission = None
        if initial and not (resume or saved or saved_modes or binding.parent or binding.switch
                            or options.fork_from or retained or binding.row):
            new_thread_permission = os.environ.get("SKID_MANAGED_NEW_THREAD_PERMISSION") or None
            if new_thread_permission is not None and new_thread_permission not in PERMISSION_LEVELS:
                raise LaunchRefused("new_thread_permission_unavailable")
        if subscriber:
            from ._worker_antigravity import open_antigravity

            if saved_modes or delegated_modes or binding.parent or options.fork_from or options.worktree or options.add_dir:
                raise LaunchRefused("antigravity_grant_unverified")
            if resume and not binding.row:
                raise LaunchRefused("native_history_unavailable")
            async with open_antigravity(
                executable, cwd, worker.session, home=profile_home.parent,
                expected_account=subscriber.account, executable_sha256=subscriber.executable_sha256,
                tier=subscriber.tier, grant="interactive-profile", model=model, effort=effort, resume=resume,
            ) as agent:
                yield agent
        elif options.provider == "codex":
            from ._codex_worker_controls import ArchiveSelectionUnavailable
            from ._worker_codex import CodexWorker

            def record_native_owner(pid: int, start_identity: str, socket_path: Path) -> None:
                replace_file(
                    options.results / f"managed-{options.socket.name}.native.json",
                    json.dumps(
                        {
                            "launchId": os.environ.get("SKID_LAUNCH_ID", ""),
                            "pid": pid,
                            "startIdentity": start_identity,
                            "socket": str(socket_path),
                        }
                    ).encode(),
                )

            def record_archive_progress(state: str) -> None:
                replace_file(
                    options.results / f"launch-{generation}.native-archive",
                    json.dumps({"launch": generation, "public": binding.public, "native": resume,
                                "account": worker.input_account, "cwd": str(cwd), "profile": profile,
                                "state": state}).encode(),
                )

            if not resume and "permission" not in saved_modes:
                # /clear opens a new native thread. Use the outgoing thread's observed
                # preset through the same project and administrator checks as its birth.
                # A custom policy comes from current native configuration, then readback.
                new_thread_permission = selection.get("permission_preset", new_thread_permission)
            try:
                async with CodexWorker.open(
                    executable,
                    cwd,
                    worker.session,
                    model,
                    effort,
                    options.approval_policy,
                    options.sandbox,
                    resume,
                    additional_dirs=tuple(options.add_dir),
                    moving=bool((binding.worktree_source or binding.worktree_recovery) and resume and initial),
                    fork_from=initial_fork,
                    fork_cwd=source_cwd,
                    restore_archive=restore_native and initial,
                    retained_account=retained if initial else "",
                    saved_modes=saved_modes,
                    new_thread_permission=new_thread_permission,
                    qualification=check_operations,
                    owner_fd=owner_fd,
                    output=worker.outputs,
                    on_native_start=record_native_owner,
                    archive_progress=record_archive_progress if restore_native and initial else None,
                ) as provider:
                    provider.has_thread_references = lambda action: bool(
                        worker.inputs.entries.get(action, {}).get("thread_references")
                    )
                    yield provider
            except ArchiveSelectionUnavailable as error:
                raise LaunchRefused(str(error)) from None
        else:
            permission = selection.get("permission_mode") or options.permission_mode
            from ._worker_claude import ClaudeWorker

            move_from = binding.worktree_source if resume and initial else None
            if (recovery := binding.worktree_recovery) and resume and initial:
                from ._retained_conversations import claude_rows

                moved = await asyncio.to_thread(
                    claude_rows, profile_home, worker.input_account, str(recovery), "", resume
                )
                if moved["conversations"]:
                    move_from = recovery
            if retained and initial:
                from ._retained_conversations import claude_rows

                page = await asyncio.to_thread(
                    claude_rows, profile_home, retained, str(move_from or source_cwd), "", fork_native or resume
                )
                if not page["conversations"]:
                    raise LaunchRefused("retained_selection_changed")
            from ._claude_trust import workspace_trusted

            if not await asyncio.to_thread(workspace_trusted, cwd, session_home=session_home):
                raise LaunchRefused("workspace_trust_required")
            await ClaudeWorker.check_account(executable, cwd)
            worker.claude_dialogs = ClaudeResumeDialogs(worker)
            async with ClaudeWorker.open(
                executable,
                cwd,
                worker.session,
                model,
                effort,
                permission,
                "" if empty_claude else resume,
                empty_session_id=empty_claude,
                output=worker.outputs,
                stopping=worker.closed,
                checkpoint_restore=initial and os.environ.get("SKID_CHECKPOINT_RESTORE") == "true",
                resume_dialogs=worker.claude_dialogs,
                prompt_suggestions=_prompt_suggestions.enabled(options.results, binding.public),
                additional_dirs=tuple(options.add_dir),
                qualification=check_operations,
                saved_modes=saved_modes,
                new_thread_permission=new_thread_permission,
                fork_from=initial_fork,
                fork_cwd=source_cwd,
                move_from=move_from,
                on_workspace=os.chdir,
                session_home=session_home,
            ) as provider:
                yield provider

    if options.worktree or binding.worktree_source is not None:
        from ._project_action_runs import setup

        if options.provider == "claude":
            from ._claude_trust import workspace_trusted

            if not await asyncio.to_thread(workspace_trusted, cwd, session_home=session_home):
                raise LaunchRefused("workspace_trust_required")
        await asyncio.to_thread(
            setup, options.results, _worktrees._record(options.results, options.socket.name, generation),
            binding.public,
        )

    @asynccontextmanager
    async def provider_binding(initial: bool) -> AsyncIterator[Provider]:
        async with AsyncExitStack() as transport:
            requests.begin_binding()
            try:
                yield await transport.enter_async_context(open_provider(initial, selection))
            finally:
                requests.end_binding()

    async with AsyncExitStack() as native:
        provider = await native.enter_async_context(provider_binding(not replace_empty))
        if replace_empty and selection and worker.reopen_settings(provider) != selection:
            raise LaunchRefused("native_session_settings_changed")
        await bind_initial(provider)
        service = asyncio.create_task(worker.serve(options.socket, provider))
        try:
            while True:
                request = asyncio.create_task(worker.session_changes.get())
                try:
                    done, _ = await asyncio.wait((service, request), return_when=asyncio.FIRST_COMPLETED)
                    if service in done:
                        await service
                        return
                    kind, action, ready = request.result()
                finally:
                    request.cancel()
                    await asyncio.gather(request, return_exceptions=True)
                if worker.retiring and worker.retiring != action:
                    ready.set_exception(UnsupportedCapability("The session is closing", reason="session_closing"))
                    continue
                worker.rebinding = True
                try:
                    if not worker.parked:
                        if kind in ("park", "roots") and provider.review_workspace != str(cwd):
                            raise UnsupportedCapability("The selected workspace changed", reason="workspace_changed")
                        await provider.capture_settings()
                        selection = worker.reopen_settings(provider)
                        if kind in ("park", "roots"):
                            if kind == "roots" and provider.busy():
                                raise UnsupportedCapability("The active turn still owns this workspace", reason="workspace_in_use")
                            await provider.prepare_restart()
                            # Let the original input seal its result before closing its receiver.
                            if kind == "park" and (turn := worker.turn):
                                async with asyncio.timeout(8):
                                    await asyncio.shield(turn)
                        resume = provider.thread_id
                        empty_claude = resume if getattr(provider, "restart_empty", False) else ""
                        await native.aclose()
                        if kind == "roots":
                            worker.parked = True
                    if kind == "park":
                        worker.parked = True
                        worker.queue_held_for_restart = any(
                            entry.get("orchestration_mode") != "independent" for _, entry in worker.inputs.queued()
                        )
                        await provider.refresh_restart_catalog(executable)
                        ready.set_result(None)
                        continue
                    fresh = kind == "fresh"
                    if fresh:
                        worker.session.review_view = ReviewView()
                        resume = empty_claude = ""
                    replacement = await native.enter_async_context(provider_binding(False))
                    if replacement.review_workspace != str(cwd):
                        raise SessionMismatch("Provider reopened in another working directory")
                    actual = worker.reopen_settings(replacement)
                    opened_dirs = tuple(map(str, options.add_dir))
                    added = set(opened_dirs).difference(worker.additional_directories)
                    expected = dict(selection)
                    if added and options.provider == "codex" and expected.get("sandbox", "").startswith("{"):
                        # Workspace-write includes the expanded roots in its policy. Every
                        # other sandbox grant and every existing root must still match.
                        policy = json.loads(expected["sandbox"])
                        actual_sandbox = actual.get("sandbox")
                        if policy.get("type") == "workspaceWrite" and isinstance(actual_sandbox, str):
                            reported = json.loads(actual_sandbox)
                            roots = set(policy.pop("writableRoots"))
                            if set(reported.pop("writableRoots")) == roots | added and reported == policy:
                                expected["sandbox"] = actual_sandbox
                    if any(actual.get(k) != v for k, v in expected.items()):
                        raise SessionMismatch("Provider reopened with different settings")
                    if fresh:
                        binding.start_fresh(action, replacement.thread_id, actual)
                        if options.worktree or binding.worktree_source is not None:
                            _worktrees.bind(options.results, options.socket.name, generation,
                                            cwd, binding.public, replacement.thread_id)
                        worker.inputs.data["nativeThread"] = replacement.thread_id
                        worker.inputs.data["occupied"] = False
                        worker.inputs.save()
                        worker.view = worker.session.review_view
                        worker.view.history = binding.history
                        worker.work_views.clear()
                    elif replacement.thread_id != resume:
                        raise SessionMismatch("Provider reopened another conversation")
                    provider = replacement
                    worker.bind_provider(provider)
                    worker.additional_directories = opened_dirs
                    ready.set_result(None)
                except NativeWriterExitUnconfirmed as error:
                    ready.set_exception(error)
                    raise
                except Exception as error:
                    if kind == "roots" and not worker.parked and provider.connected:
                        ready.set_exception(error)
                    elif kind in ("resume", "roots"):
                        try:
                            await native.aclose()
                        except NativeWriterExitUnconfirmed as unsafe:
                            ready.set_exception(unsafe)
                            raise
                        ready.set_exception(UnsupportedCapability(
                            "Could not reopen the selected session", reason="session_resume_failed"))
                    elif kind == "park" and worker.parked:
                        ready.set_exception(UnsupportedCapability(
                            "Agent stopped, but its extensions could not be discovered",
                            reason="agent_stopped_catalog_unavailable"))
                    elif kind == "park" and provider.connected:
                        ready.set_exception(error)
                    else:
                        if kind == "fresh":
                            worker._record(action, "refused", reason="fresh_context_unavailable")
                        ready.set_exception(ProtocolDefect("Session replacement unconfirmed"))
                        raise
                finally:
                    worker.rebinding = False
        finally:
            worker.closed.set()
            await asyncio.gather(service, return_exceptions=True)
            if worker.retiring:
                await native.aclose()
                _app_lifecycle.writer_closed(worker)


def main() -> None:
    if sys.argv[1:2] == ["--managed-worktree-handoff"]:
        from ._worktree_handoff import main as move

        return move(sys.argv[2:])
    if sys.argv[1:2] == ["--managed-worktrees"]:
        from ._worktrees import main as worktrees

        return worktrees(sys.argv[2:])
    if sys.argv[1:2] == ["--workspace-trust"]:
        from ._claude_trust import main as workspace_trust

        workspace_trust(sys.argv[2:])
        return
    if sys.argv[1:2] == ["--list-conversations"]:
        from ._retained_conversations import main as list_conversations

        list_conversations(sys.argv[2:])
        return
    from ._worker_qualification import ACCOUNT_OPERATIONS

    checking = sys.argv[1:2] == ["--check-executable"]
    parser = argparse.ArgumentParser(description="run one managed coding conversation")
    parser.add_argument("--session-protocol", action="version", version=_SESSION_PROTOCOL)
    parser.add_argument("--managed-execution", action="version", version=_EXECUTION_BACKEND)
    parser.add_argument("--passage-protocol", action="version", version=_PASSAGE_PROTOCOL)
    parser.add_argument("provider", choices=("codex", "claude", "antigravity"))
    agy_account = parser.add_mutually_exclusive_group()
    agy_account.add_argument("--agy-account")
    agy_account.add_argument("--agy-active", action="store_true")
    if checking:
        parser.add_argument("executable", type=Path)
        parser.add_argument("--resume", action="store_true")
        parser.add_argument("--workspace", type=Path)
        parser.add_argument(
            "--account-operation", choices=sorted(set().union(*ACCOUNT_OPERATIONS.values()))
        )
    else:
        parser.add_argument("--socket", type=Path, required=True)
        parser.add_argument("--results", type=Path, required=True)
        parser.add_argument("--executable")
        parser.add_argument("--birth-permit")
    parser.add_argument("--model")
    parser.add_argument("--effort")
    parser.add_argument("--add-dir", action="append", type=Path, default=[])
    parser.add_argument("--trust-additional-dirs", action="store_true")
    parser.add_argument("--worktree", action="store_true")
    parser.add_argument("--delegated-worktree", dest="worktree", action="store_const", const="delegated")
    repos = parser.add_mutually_exclusive_group()
    repos.add_argument("--worktree-repo", action="append", type=Path)
    repos.add_argument("--no-worktree-repos", dest="worktree_repo", action="store_const", const=[])
    parser.add_argument("--worktree-branch")
    parser.add_argument("--worktree-base-ref")
    parser.add_argument("--require-git-project", action="store_true")
    parser.add_argument("--fork-from")
    parser.add_argument("--home-trust-launch")
    parser.add_argument("--permission-mode")
    parser.add_argument("--approval-policy")
    parser.add_argument("--sandbox")
    options = parser.parse_args(sys.argv[2:] if checking else None)
    if (options.agy_account or options.agy_active) and options.provider != "antigravity":
        parser.error("Antigravity account options require antigravity")
    if options.provider == "antigravity" and (
        options.worktree or options.add_dir or options.permission_mode or options.approval_policy or options.sandbox
    ):
        parser.error("this Antigravity grant supports only a direct interactive workspace")
    if options.provider == "codex" and "CODEX_HOME" not in os.environ:
        # A direct personal worker and its operation qualification use Codex's
        # same default. Named host routes always supply the selected home.
        os.environ["CODEX_HOME"] = str(Path.home() / ".codex")
    if (
        options.worktree_repo is not None or options.worktree_branch or options.worktree_base_ref
    ) and not options.worktree:
        parser.error("repository selection requires a worktree")
    if options.require_git_project and (
        not options.worktree or not options.worktree_base_ref or options.fork_from
    ):
        parser.error("a fresh git worktree and selected base are required")
    if options.fork_from is not None and (
        not options.worktree or not _valid_uuid(options.fork_from)
    ):
        parser.error("a worktree fork requires a saved conversation UUID")
    if options.home_trust_launch and (
        options.provider != "claude" or not _valid_uuid(options.home_trust_launch)
    ):
        parser.error("home trust requires a Claude launch UUID")
    if options.provider == "codex" and options.permission_mode:
        parser.error("--permission-mode applies to claude")
    if options.trust_additional_dirs and (options.provider != "claude" or not options.add_dir):
        parser.error("additional directory trust requires selected Claude directories")
    if options.provider == "claude" and (options.sandbox or options.approval_policy):
        parser.error("--sandbox and --approval-policy apply to codex")
    if checking:
        from ._worker_qualification import qualification_checker

        if not options.executable.is_absolute():
            parser.error("the provider executable must be an absolute path")
        grants = qualification_checker(
            options.executable, options.provider, options, account_operations=bool(options.account_operation)
        )(None)
        if options.account_operation:
            if (
                options.account_operation not in ACCOUNT_OPERATIONS[options.provider]
                or options.resume
                or options.worktree
                or options.workspace is not None
                or options.home_trust_launch
                or options.add_dir
                or options.account_operation not in grants
            ):
                raise SystemExit(1)
            return
        if refusal := _launch_refusal(options, options.resume, grants):
            if options.provider == "antigravity":
                raise SystemExit(86 if options.agy_account else 88)
            raise SystemExit(
                79
                if refusal in ("worktree_unverified", "worktree_setup_required")
                else 80
                if refusal == "additional_directories_unverified"
                else 1
            )
        if options.agy_active:
            from ._worker_antigravity import check_interactive_settings

            try:
                check_interactive_settings(Path.home(), options.workspace)
            except LaunchRefused as refusal:
                raise SystemExit({"settings_missing": 83, "workspace_untrusted": 85}.get(refusal.code, 84)) from None
        if refusal := _check_additional_directories(options):
            raise SystemExit(81 if refusal == "additional_directory_trust_required" else 82)
        if options.workspace is not None and options.provider == "claude":
            from ._claude_trust import workspace_trusted

            if not workspace_trusted(
                options.workspace, session_home=bool(options.home_trust_launch)
            ):
                raise SystemExit(77)
        return
    options.socket = options.socket.absolute()
    options.results = options.results.absolute()
    try:
        # The gateway owns conversations. This claim protects the socket and draft of
        # this worker lifetime, including the interval before the provider opens.
        lock = options.results / f"managed-{options.socket.name}.lock"
        with os.fdopen(os.open(lock, os.O_CREAT | os.O_RDWR, 0o600), "rb+") as owner:
            fcntl.flock(owner, fcntl.LOCK_EX | fcntl.LOCK_NB)
            if options.birth_permit is not None:
                permit = options.birth_permit
                if not _valid_uuid(permit) or permit != os.environ.get("SKID_LAUNCH_ID"):
                    raise SystemExit("invalid managed launch permit")
                # Revocation and all delayed executors compete on one permanent
                # name, even if a resumed conversation reuses an older socket.
                path = options.results / f"birth-{permit}.permit"
                if not replace_file(path, b"consumed\n", exclusive=True):
                    raise SystemExit("managed launch permit already settled")
                if sys.platform == "darwin":
                    with path.open("rb+") as sealed:
                        fcntl.fcntl(sealed, fcntl.F_FULLFSYNC)
            if claim := os.environ.get("SKID_CHECKPOINT_CLAIM"):
                # The gateway replaces this record under the same journal lock.
                # A delayed, superseded child must leave the new owner's socket
                # and launch receipts untouched.
                record = json.loads(Path(claim).read_bytes())
                if (
                    record.get("launchId") != os.environ.get("SKID_LAUNCH_ID")
                    or record.get("socket") != str(options.socket)
                    or record.get("conversation", {}).get("thread") != os.environ.get("SKID_RESUME_THREAD")
                    or record.get("fencedRecovery") is not True
                    or record.get("notStarted")
                ):
                    raise SystemExit("checkpoint writer claim changed")
            if options.socket.exists():
                with socket.socket(socket.AF_UNIX) as probe:
                    probe.settimeout(1)
                    try:
                        probe.connect(str(options.socket))
                    except ConnectionRefusedError:
                        if not options.socket.is_socket():
                            raise
                        options.socket.unlink()
                    else:
                        raise OSError(errno.EADDRINUSE, "worker socket in use")
            if birth := os.environ.get("SKID_LAUNCH_ID"):
                if not _valid_uuid(birth):
                    raise LaunchRefused("invalid_launch_id")
                owner.seek(0)
                owner.write((birth + "\n").encode("ascii"))
                owner.truncate()
                owner.flush()
                os.fsync(owner.fileno())
            try:
                asyncio.run(_run(options, owner.fileno()))
            except ExceptionGroup as group:
                # A native receive task group wraps errors raised by the launch
                # body. Only an unambiguous refusal may seal the birth as failed.
                cause: BaseException = group
                while isinstance(cause, BaseExceptionGroup) and len(cause.exceptions) == 1:
                    cause = cause.exceptions[0]
                if isinstance(cause, LaunchRefused):
                    raise cause from None
                raise
    except LaunchRefused as error:
        # The host verifies this generation released its writer before recovery.
        ident = os.environ.get("SKID_LAUNCH_ID", "")
        reason = error.code
        if _valid_uuid(ident):
            refusal = {"id": ident, "state": "refused", "reason": reason}
            if error.message != reason:
                refusal["message"] = error.message
            replace_file(
                options.results / f"launch-{options.socket.name}.failed",
                json.dumps(refusal).encode(),
            )
        print(f"worker unavailable · {error.message}", file=sys.stderr)
        raise SystemExit(1) from None
    except (EOFError, KeyboardInterrupt):
        return
    except (AgentRuntimeError, AgentRuntimeDefect, ImportError, OSError, ExceptionGroup) as error:
        print(f"worker unavailable · {type(error).__name__}", file=sys.stderr)
        raise SystemExit(1) from None


if __name__ == "__main__":
    main()
