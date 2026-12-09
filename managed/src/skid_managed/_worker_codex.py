"""The managed worker's single-writer Codex conversation."""

from __future__ import annotations

import asyncio
import base64
import json
import os
import time
from collections import deque
from collections.abc import AsyncIterator, Callable, Mapping
from contextlib import asynccontextmanager, contextmanager, suppress
from dataclasses import dataclass, field
from datetime import UTC, datetime
from hashlib import sha256
from pathlib import Path
from typing import Any, Literal
from uuid import UUID, uuid4

from . import (
    _codex_mcp_apps,
    _codex_standing,
    _codex_stop,
    _project_init,
    _sent_message,
    _tool_images,
)
from . import _codex_worker_controls as controls
from ._action_forms import GOAL_STATUSES, goal_form
from ._app_history import AppHistory
from ._codex_decisions import (
    command_choices,
    elicitation_form,
    mcp_choices,
    mcp_family,
    policy_effect,
)
from ._codex_visible import assistant_markdown, delegated_output
from ._input_attachments import (
    CODEX_ROOT_QUESTION_STEER,
    IMAGE_TYPES,
    ComposedInput,
    Input,
    base64_part_digest,
    composed_digest,
    native_digest,
    require_input,
)
from ._input_history import InputBindings, TimedInput, native_input_text
from ._limits import _MAX_MESSAGE_BYTES
from ._review_items import (
    ProposedPlan,
    block,
    codex_code_files,
    codex_file_change,
    command_approval_heading,
    display_json,
    file_approval_heading,
    in_conversation,
    review_timestamp,
    tool_content,
    visible_text,
)
from ._review_steps import CODEX_EXCLUSIONS, State, codex_event, codex_review_subject, codex_step
from ._selection import Selection, selection
from ._session_interaction import SessionInteraction
from ._workflow_output import HANDOFF, WorkflowOutput
from ._workflow_output import SERVER as WORKFLOW_SERVER
from .codex_app_server import (
    CODEX_THREAD_SOURCES,
    CodexAppServerClient,
    CodexAppServerConfig,
    CodexAppServerResponseError,
    CodexConnectionUnavailable,
    CodexNotification,
    CodexRequestId,
    CodexServerRequest,
    CodexStdioEndpoint,
    CodexThread,
    managed_codex_endpoint,
)
from .codex_control import codex_message_reset, codex_quota_reset
from .errors import (
    AgentRuntimeDefect,
    AgentRuntimeError,
    IncompleteNativeAction,
    InvalidAgentRequest,
    LaunchRefused,
    ProtocolDefect,
    RecallNotSent,
    SessionMismatch,
    UnsupportedCapability,
)
from .worker import LAUNCH_ENVIRONMENT, Attention, Outcome, _valid_uuid


@dataclass
class _ItemObservation:
    started_at: int | None
    observed_at: datetime = field(default_factory=lambda: datetime.now(UTC))
    observed_ns: int = field(default_factory=time.monotonic_ns)
    raw_selector: dict[str, str] | None = None
    stream: dict[str, bytes] = field(default_factory=dict)


@dataclass
class _Turn:
    id: str
    thread: str
    source_profile: dict[str, object] | None
    done: asyncio.Future[Outcome] = field(
        default_factory=lambda: asyncio.get_running_loop().create_future()
    )
    items: dict[str, dict[str, Any]] = field(default_factory=dict)
    item_observations: dict[str, _ItemObservation] = field(default_factory=dict)
    ledger: dict[str, Any] = field(default_factory=dict)
    answer: str = ""
    completed_plan: str = ""
    final_item: str = ""
    completed_questions: dict[str, dict[str, Any]] = field(default_factory=dict)
    progress: dict[str, str] = field(default_factory=dict)
    input_vetoed: bool = False
    review: bool = False
    review_delegate: str | None = None
    scope: _codex_stop.StopTurn = field(init=False)

    def __post_init__(self) -> None:
        self.scope = _codex_stop.StopTurn(self.thread, self.id)

    def completed_output(self, item: dict[str, Any]) -> None:
        if _message(item) == "final":
            self.answer = item["text"]
        elif item["type"] == "plan" and item["text"].strip():
            self.completed_plan = item["text"]


@dataclass(slots=True)
class _UnconfirmedSelection:
    read_started: bool = False


@dataclass
class _Admission:
    text: Input
    queued: bool
    changed: asyncio.Event = field(default_factory=asyncio.Event)
    observed: tuple[_Turn, str] | None = None
    ended_turns: set[str] = field(default_factory=set)
    previous_turn: str | None = None
    queue_id: str | None = None
    recall: Literal["unknown", "recalled"] | None = None

    @property
    def needs_receipt_check(self) -> bool:
        return bool(self.ended_turns) or self.recall == "unknown"


class CodexWorker:
    attachment_provider = "Codex"

    @property
    def can_steer(self) -> bool:
        turn = self._active.get(self.root_id or "")
        if turn is not None and turn.review:
            return False
        pending = self.client.pending_callbacks
        if not any(request.kind == "permission" for request in pending):
            return self.session.interaction is None
        if len(pending) != 1 or turn is None:
            return False
        request = pending[0]
        mode = self.effective.get("collaborationMode")
        return (
            request.method == "item/tool/requestUserInput"
            and request.params.get("isBlocking") is True
            and request.params.get("threadId") == self.thread.id
            and request.params.get("turnId") == turn.id
            and isinstance(mode, dict)
            and mode.get("mode") == "plan"
            and turn.source_profile == self.qualification_settings()
            and self.permits("request.answer.question.root")
            and self.permits(CODEX_ROOT_QUESTION_STEER)
        )

    @property
    def blocking_question(self) -> bool:
        return any(
            request.method == "item/tool/requestUserInput"
            and request.params.get("isBlocking") is True
            for request in self.client.pending_callbacks
        )

    def _check_direct_input(self, text: Input, action: str, *, steering: bool) -> None:
        if not self.can_steer:
            raise UnsupportedCapability("Codex cannot accept direct input during this work")
        if isinstance(text, ComposedInput):
            self.validate_input(text, "steer" if steering else "send")
        if self.blocking_question:
            if (
                self.has_thread_references(action)
                or isinstance(text, ComposedInput)
                and (not steering or text.has_files)
            ):
                raise UnsupportedCapability(
                    "this input is unavailable during the Codex question",
                    reason="question_text_only",
                )
            require_input(
                self.permits, CODEX_ROOT_QUESTION_STEER, text, reason="question_text_only"
            )
        elif steering:
            require_input(self.permits, "steer", text)

    @property
    def review_workspace(self) -> str | None:
        cwd = self.effective.get("cwd")
        return cwd if isinstance(cwd, str) else None

    def __init__(
        self,
        client: CodexAppServerClient,
        thread: CodexThread,
        session: SessionInteraction,
    ) -> None:
        self.client = client
        self.launch_writable_roots: list[str] = []
        self.permits: Callable[[str], bool] = lambda _operation: False
        self.thread = thread
        self.session = session
        if session.bind_native_view:
            session.bind_native_view(thread.id)
        self.view = session.review_view
        self.view.question_owner = (session.question_files, "codex", thread.id)
        self.effective = dict(thread.settings)
        self._selection: Selection | _UnconfirmedSelection = selection(
            self.effective.get("model"), self.effective.get("reasoningEffort"),
        )
        self._selection_pending = False
        self._selection_read: asyncio.Task[object] | None = None
        self._selection_reroute: str | None = None
        metadata = self.effective["thread"]
        self.session_title = metadata.get("name") if isinstance(metadata, dict) else None
        if isinstance(metadata, dict):
            self.effective["environments"] = metadata.get("environments")
        self.rerouted = False
        self.attention: Attention | None = None
        self.daemon_cli: tuple[Path, Path] | None = None
        self.feedback_account = ""
        self.check_input_owner: Callable[[str, str], None] = lambda _action, _operation: None
        self.has_thread_references: Callable[[str], bool] = lambda _: False
        self.warnings: deque[tuple[str, str]] = deque(maxlen=20)
        self.quota_reset: int | None = None
        self.root_id: str | None = None
        self._active: dict[str, _Turn] = {}
        self._last_turn: dict[str, dict[str, Any]] = {}
        self.prompt_suggestion: tuple[str, str] | None = None
        self._stop_lineage = _codex_stop.Lineage()
        self.portable_window: int | None = None
        self.portable_used: int | None = None
        self._native_controls: controls._Controls | None = None
        self._standing = _codex_standing.Standing()
        self._requests: dict[CodexRequestId, asyncio.Task[None]] = {}
        self._ledger_requests: dict[CodexRequestId, dict[str, Any]] = {}
        self._ledger_running: dict[tuple[str, str, str], dict[str, Any]] = {}
        self.app_captures: dict[asyncio.Task[None], str] = {}
        self.app_connections: dict[tuple[str | None, str], str] = {}
        self._waiting: dict[str, _Admission] = {}
        self._threads: dict[str, dict[str, Any]] = {}
        self._hooks: dict[tuple[str, str], dict[str, str]] = {}
        self._goal: dict[str, Any] | None = None
        self.goal_changed = asyncio.Event()
        self._goals_available = False
        self._reader = asyncio.create_task(self._receive())
        if isinstance(metadata, dict):
            for native in metadata.get("turns", []):
                if native.get("status") == "inProgress":
                    self._event("turn/started", {"threadId": thread.id, "turn": native})
                    if recovered := self._active.get(native["id"]):
                        recovered.scope.partial_history = True

    @classmethod
    @asynccontextmanager
    async def open(
        cls,
        executable: Path,
        cwd: Path,
        session: SessionInteraction,
        model: str | None,
        effort: str | None,
        approval: str | None,
        sandbox: str | None,
        resume: str = "",
        *,
        additional_dirs: tuple[Path, ...] = (),
        moving: bool = False,
        fork_from: str = "",
        fork_cwd: Path | None = None,
        restore_archive: bool = False,
        retained_account: str = "",
        saved_modes: Mapping[str, str] | None = None,
        new_thread_permission: str | None = None,
        qualification: Callable[[Mapping[str, object] | None], frozenset[str]] | None = None,
        owner_fd: int | None = None,
        output: WorkflowOutput | None = None,
        on_native_start: Callable[[int, str, Path], None] | None = None,
        archive_progress: Callable[[str], None] | None = None,
    ) -> AsyncIterator[CodexWorker]:
        environment = {
            key: value for key, value in os.environ.items() if key not in LAUNCH_ENVIRONMENT
        }
        native_home = Path(environment.get("CODEX_HOME", str(Path.home() / ".codex")))
        async with (
            managed_codex_endpoint(executable, environment, owner_fd=owner_fd) as endpoint,
            CodexAppServerClient(
                CodexAppServerConfig(
                    endpoint=endpoint,
                    request_policy="ask_owned",
                    experimental_api=True,
                    callbacks=True,
                    stock_observations=True,
                    managed_session=True,
                    client_name="skid",
                    client_title="skid",
                )
            ) as client,
        ):
            if on_native_start is not None:
                from .claude_control import ClaudeControlError, process_start_identity

                try:
                    start = process_start_identity(endpoint.native_pid)
                except ClaudeControlError:
                    raise SessionMismatch("cannot verify the Codex app-server process") from None
                on_native_start(endpoint.native_pid, start, endpoint.path)
            await cls.check_account(client)
            config: dict[str, object] = {}
            if output is not None:
                config[f"mcp_servers.{WORKFLOW_SERVER}"] = output.server()
            if effort:
                config["model_reasoning_effort"] = effort
            if reply := os.getenv("SKID_REPLY_TO"):
                config["shell_environment_policy.set.SKID_REPLY_TO"] = reply
            settings: dict[str, object] = dict(cwd=str(cwd), model=model, config=config)
            if not resume:
                settings.update(approvalPolicy=approval, sandbox=sandbox)
            saved_modes = saved_modes or {}
            select_auto = False
            preset = {}
            if permission := saved_modes.get("permission"):
                preset = await controls.launch_permission(client, str(cwd), permission)
            elif new_thread_permission:
                preset = await controls.new_thread_permission(
                    client, str(cwd), new_thread_permission, approval, sandbox
                )
                select_auto = bool(preset) and new_thread_permission == "Auto"
            if preset:
                # The API accepts either sandbox or a named permissions profile.
                settings.pop("sandbox", None)
                settings.update(preset)
            workspace_roots = list(dict.fromkeys(map(str, (cwd, *additional_dirs))))
            if additional_dirs or moving:
                settings["runtimeWorkspaceRoots"] = workspace_roots
            from ._retained_conversations import scope
            from .archive import ArchiveError

            account = ""
            try:
                account = scope("Codex", native_home)
            except (ArchiveError, OSError):
                pass  # no account proof means no native feedback export
            if (resume or fork_from) and retained_account:
                from ._retained_conversations import codex_rows

                try:
                    page = await codex_rows(
                        client,
                        retained_account,
                        str(fork_cwd if fork_from else cwd),
                        "",
                        fork_from or resume,
                    )
                except ArchiveError:
                    raise controls.ArchiveSelectionUnavailable(
                        "retained_selection_changed"
                    ) from None
                rows = page["conversations"]
                if len(rows) != 1 or rows[0]["archived"] != restore_archive:
                    raise controls.ArchiveSelectionUnavailable("retained_selection_changed")
            if resume:
                await controls.read_before_resume(client, resume, cwd, restore=restore_archive,
                                                 archive_progress=archive_progress)
            try:
                if resume:
                    thread = await client.thread_resume(resume, **settings)
                    if thread.id != resume:
                        raise SessionMismatch("Codex resumed a different conversation")
                elif fork_from:
                    files = session.question_files
                    pin = files.begin_fork(fork_from)
                    thread = await client.thread_fork(
                        fork_from, **settings, deferGoalContinuation=True, excludeTurns=True
                    )
                    metadata = thread.settings.get("thread")
                    if (
                        thread.id == fork_from
                        or not isinstance(metadata, dict)
                        or metadata.get("forkedFromId") != fork_from
                    ):
                        raise ProtocolDefect("Codex did not confirm the selected fork parent")
                    await controls.retain_fork_files(client, files, pin, thread.id)
                else:
                    thread = await client.thread_start(
                        **settings,
                        historyMode="paginated",
                    )
            except CodexAppServerResponseError as error:
                if (
                    resume
                    and not fork_from
                    and error.method == "thread/resume"
                    and error.code == -32600
                    and error.detail == f"thread {resume} already has an active writer"
                ):
                    if restore_archive:
                        if archive_progress:
                            archive_progress("restored_already_open")
                        raise LaunchRefused("restored_already_open") from None
                    raise LaunchRefused("native_writer_active") from None
                data = error.data
                if (
                    not resume
                    and not fork_from
                    and isinstance(data, dict)
                    and data.get("reason") == "cloudConfigBundle"
                    and data.get("errorCode") == "Auth"
                    and data.get("action") == "relogin"
                ):
                    raise LaunchRefused("credential_rejected") from None
                raise
            if (additional_dirs or moving) and thread.settings.get("runtimeWorkspaceRoots") != workspace_roots:
                raise ProtocolDefect("Codex did not confirm the selected workspace roots")
            worker = cls(client, thread, session)
            worker.launch_writable_roots = workspace_roots[1:]
            worker.feedback_account = account
            if (home := environment.get("CODEX_HOME")) and Path(home).is_absolute():
                worker.daemon_cli = executable, Path(home).resolve()
            try:
                if preset and controls.effective_permission(worker) != (
                    preset["permissions"], preset["approvalPolicy"], preset["approvalsReviewer"]
                ):
                    raise LaunchRefused(
                        "launch_permission_unconfirmed",
                        message="Codex did not confirm the requested permission profile, sandbox, approval policy and reviewer",
                    )
                await controls.initialize(worker, launch_effort=effort)
                if saved_modes or select_auto:
                    worker.permits = lambda operation: bool(
                        qualification
                        and operation in qualification(worker.qualification_settings())
                    )
                    if select_auto:
                        saved_modes = {**saved_modes, "permission": "Auto"}
                    await controls.restore_modes(worker, saved_modes)
                if new_thread_permission and not controls.within_new_thread_limit(
                    worker, new_thread_permission
                ):
                    raise LaunchRefused(
                        "new_thread_permission_unavailable",
                        message=f"Codex did not confirm a policy within the {new_thread_permission} permission limit",
                    )
                if not (resume or fork_from):
                    saved = await worker._materialize_fresh_rollout()
                    if saved is None:
                        raise LaunchRefused("conversation_not_saved")
                    if (modes := worker.delegation_modes()) and not await worker._persist_fresh_grant(Path(saved["path"]), modes):
                        raise LaunchRefused("launch_permission_unconfirmed")
                try:
                    await worker.goal("get", {})
                except CodexAppServerResponseError:
                    # Unavailable under this effective profile.
                    pass
                yield worker
            finally:
                # The reader must remain available to deliver work and answer decisions
                # while native shutdown waits for an admission racing the idle sample.
                if not await client.drain_managed():
                    worker._reader.cancel()
                await asyncio.gather(worker._reader, return_exceptions=True)
                if reading := worker._selection_read:
                    reading.cancel()
                    await asyncio.gather(reading, return_exceptions=True)
                for task in worker._stop_lineage.late_tasks:
                    task.cancel()
                await asyncio.gather(*worker._stop_lineage.late_tasks, return_exceptions=True)
                for capture in worker.app_captures:
                    capture.cancel()
                await asyncio.gather(*worker.app_captures, return_exceptions=True)
                await controls.close(worker)
                for task in worker._requests.values():
                    task.cancel()
                await asyncio.gather(*worker._requests.values(), return_exceptions=True)

    @property
    def thread_id(self) -> str:
        return self.thread.id

    async def mcp_app_request(
        self, source: dict[str, Any], method: str, params: dict[str, Any]
    ) -> dict[str, Any]:
        try:
            return await _codex_mcp_apps.request(self, source, method, params)
        except (CodexAppServerResponseError, AgentRuntimeDefect) as error:
            raise UnsupportedCapability("Codex could not complete the MCP App request") from error

    async def fork_point(self) -> dict[str, object]:
        if not self.connected or not self.permits("thread.fork"):
            return {}
        cursor = None
        try:
            while True:
                result = await self.client.request(
                    "thread/turns/list",
                    {
                        "threadId": self.thread_id,
                        "itemsView": "notLoaded",
                        "sortDirection": "desc",
                        "limit": 100,
                        "cursor": cursor,
                    },
                )
                if not isinstance(result, dict) or not isinstance(result.get("data"), list):
                    return {}
                for turn in result["data"]:
                    if (
                        isinstance(turn, dict)
                        and turn.get("status") == "completed"
                        and isinstance(turn.get("id"), str)
                    ):
                        return {"fork_point": turn["id"]}
                cursor = result["nextCursor"]
                if not cursor:
                    return {"fork_empty": True}
        except CodexAppServerResponseError as error:
            if error.is_unmaterialized_history(self.thread_id):
                return {"fork_empty": True}
            return {}

    async def unread_revision(self) -> str:
        try:
            reply = await self.client.request(
                "thread/read", {"threadId": self.thread.id, "includeTurns": False}
            )
        except CodexAppServerResponseError:
            return ""
        if not isinstance(reply, dict):
            return ""
        returned = reply.get("thread")
        if not isinstance(returned, dict) or returned.get("id") != self.thread.id:
            return ""
        state = reply.get("readState")
        if isinstance(state, dict) and state.get("firstUnread") is not None:
            revision = state.get("revision")
            if isinstance(revision, str) and revision:
                return revision
        return ""

    @staticmethod
    async def check_account(client: CodexAppServerClient) -> None:
        try:
            account = await client.account()
        except CodexConnectionUnavailable:
            raise LaunchRefused("provider_unavailable") from None
        except CodexAppServerResponseError as error:
            if isinstance(error.data, dict) and error.data.get("action") == "relogin":
                raise LaunchRefused("credential_rejected") from None
            raise LaunchRefused("provider_unavailable") from None
        if (
            not isinstance(account, dict)
            or "account" not in account
            or type(account.get("requiresOpenaiAuth")) is not bool
        ):
            raise LaunchRefused("provider_unavailable")
        if account.get("account") is None and account["requiresOpenaiAuth"]:
            raise LaunchRefused("credential_unavailable")

    async def page(
        self, cursor: str, direction: str = "asc", *, work_id: str = ""
    ) -> dict[str, Any]:
        thread = work_id or self.thread.id
        if thread != self.thread_id and (
            thread not in self.client.children or self._history_mode(thread) is None
        ):
            await self._child_info(thread)
        mode = self._history_mode(thread)
        if mode is None:
            raise ProtocolDefect("Codex did not identify this thread's history format")
        try:
            return await _page(self.client, self.thread_id, thread, cursor, direction, mode, self.view.history)
        except CodexAppServerResponseError as error:
            if not controls.missing_fresh_memory_history(self, thread, cursor, error):
                raise
            return {"blocks": [], "next_cursor": ""}

    async def app_items(
        self, native: str, turn: str, items: list[str]
    ) -> dict[str, dict[str, Any]]:
        if native != self.thread_id or self._history_mode(native) != "paginated":
            return {}
        requested = {item for item in items if not _positional_id(item)}
        if not requested:
            return {}
        try:
            result = await self.client.request(
                "thread/items/read",
                {"threadId": native, "turnId": turn, "itemIds": sorted(requested)},
                timeout_seconds=0.25,
            )
        except (CodexAppServerResponseError, CodexConnectionUnavailable, ProtocolDefect):
            return {}
        entries = result.get("data") if isinstance(result, dict) else None
        if not isinstance(entries, list):
            return {}
        found = {}
        for entry in entries:
            if (
                not isinstance(entry, dict)
                or entry.get("turnId") != turn
                or entry.get("threadId", native) != native
                or not isinstance(item := entry.get("item"), dict)
                or not isinstance(ident := item.get("id"), str)
                or ident not in requested
                or ident in found
                or not isinstance(item.get("type"), str)
            ):
                return {}
            found[ident] = entry
        return {
            ident: _row(native, native, turn, entry["item"], turn)
            for ident, entry in found.items()
            if not entry.get("outputDeferred") and entry["item"].get("status") != "inProgress"
        }

    async def shell_source(self, native: str, turn: str, item: str) -> dict[str, Any] | None:
        try:
            record = await self._turn_info(native, turn, full=True)
        except CodexAppServerResponseError:
            return None
        if record and record.get("status") == "completed":
            for entry, cutoff in _legacy_passage_items(record):
                if entry.get("id") == item and entry.get("type") == "agentMessage":
                    return _row(native, native, turn, entry, cutoff)
        return None

    def _history_mode(self, thread: str) -> str | None:
        metadata = (
            self.effective.get("thread") if thread == self.thread_id else self._threads.get(thread)
        )
        mode = metadata.get("historyMode") if isinstance(metadata, dict) else None
        return mode if mode in ("legacy", "paginated") else None

    async def _child_info(self, thread: str) -> None:
        # A fork may replay activity from its source. Only native ancestry
        # establishes a child's identity, even when viewing a saved citation.
        chain: dict[str, tuple[str, dict[str, Any]]] = {}
        child = thread
        while child != self.thread.id:
            if child in chain:
                raise ProtocolDefect("Codex returned a cycle in the native child tree")
            try:
                result = await self.client.request(
                    "thread/read", {"threadId": child, "includeTurns": False}
                )
            except CodexAppServerResponseError as error:
                if error.code in (-32600, -32602):
                    raise SessionMismatch("unknown Codex child") from None
                raise
            info = result.get("thread") if isinstance(result, dict) else None
            if not isinstance(info, dict) or info.get("id") != child:
                raise ProtocolDefect("Codex returned a different thread")
            parent = self.client.child_parent(info)
            if parent is None:
                raise SessionMismatch("work is outside this Codex conversation")
            chain[child] = (parent, info)
            if parent in self.client.children:
                break
            child = parent
        for verified, (parent, info) in chain.items():
            self.client.children[verified] = parent
            self._threads[verified] = self._threads.get(verified, {}) | info

    async def _child_activity(self, child: str, state: str) -> None:
        try:
            await self._child_info(child)
        except SessionMismatch:
            return
        self._threads[child]["activity"] = state
        legacy = self._history_mode(child) == "legacy"
        try:
            page = await self.client.request(
                "thread/turns/list",
                {
                    "threadId": child,
                    "itemsView": "full" if legacy else "notLoaded",
                    "sortDirection": "desc",
                    "limit": 1,
                },
            )
        except CodexAppServerResponseError as error:
            if error.is_unmaterialized_history(child):
                return
            raise
        if not isinstance(page, dict) or not page["data"]:
            return
        native = page["data"][0]
        turn_id = native["id"]
        if native["status"] == "inProgress" and turn_id not in self._active:
            self._event("turn/started", {"threadId": child, "turn": native})
            if recovered := self._active.get(turn_id):
                recovered.scope.partial_history = True
        final = native["status"] in ("completed", "interrupted", "failed")

        def observe(item: dict[str, Any], cutoff: str | None) -> None:
            self._observe_stop_item(child, turn_id, item, legacy=legacy)
            if row := _row(self.thread_id, child, turn_id, item, cutoff, streaming=not final):
                self.view.observe(row, retain=False, conversation=self.thread_id, archival=True)
            if turn_id in self._active and (final or item["type"] != "plan"):
                self._active[turn_id].completed_output(item)

        if legacy:
            for item, cutoff in _legacy_passage_items(native):
                observe(item, cutoff)
        else:
            async for _, item, _stamp in self._history_items(child, turn_id, chronological=True):
                observe(item, turn_id if final else None)
        if turn_id in self._active and final:
            self._event("turn/completed", {"threadId": child, "turn": native}, archival=True)

    def live_blocks(self) -> list[dict[str, Any]]:
        rows = []
        for turn in self._active.values():
            rows.extend(turn.completed_questions.values())
            for item in turn.items.values():
                row = _row(self.thread_id, turn.thread, turn.id, item, None, streaming=True)
                if (observation := turn.item_observations.get(item["id"])) is not None:
                    row["step"]["at"] = _codex_at(observation.started_at, observation.observed_at)
                    if observation.raw_selector:
                        row["step"]["raw"] = observation.raw_selector
                rows.append(row)
        return rows

    def live_block(self) -> dict[str, Any] | None:
        rows = self.live_blocks()
        return rows[-1] if rows else None

    async def capture_settings(self) -> dict[str, Any]:
        return {**controls.settings(self), "model": self.model}

    def qualification_settings(self) -> dict[str, object]:
        native = self.effective
        settings: dict[str, object] = {"goal_readable": self._goals_available}
        pinned = controls.stock_session_protocol(self.client)
        settings["prompt_rewind"] = pinned
        settings["manual_compaction"] = pinned
        state = self._native_controls
        settings["mcp_oauth"] = bool(pinned and state and state.oauth_servers)
        settings["feedback_upload"] = bool(
            pinned and self.feedback_account and state
            and state.registry.can_read_config and state.registry.feedback_enabled
        )
        settings["permission_profiles_readable"] = bool(
            state and state.requirements is not None and state.profiles
        )
        settings["collaboration_modes_readable"] = bool(state and state.modes)
        profile = native.get("activePermissionProfile")
        if "activePermissionProfile" in native and (
            profile is None or isinstance(profile, dict) and isinstance(profile.get("id"), str)
        ):
            settings["permission_profile"] = display_json(profile)
        if preset := controls._current_permission(self):
            settings["permission_preset"] = preset
        if isinstance(reviewer := native.get("approvalsReviewer"), str):
            settings["approvals_reviewer"] = reviewer
        if mode := self._history_mode(self.thread_id):
            settings["history_mode"] = mode
        if "serviceTier" in native and native["serviceTier"] is None:
            settings["service_tier"] = "default"
        for key, value in (
            ("model", self.model),
            ("model_provider", native.get("modelProvider")),
            ("effort", native.get("reasoningEffort")),
            ("service_tier", native.get("serviceTier")),
            ("approval_policy", native.get("approvalPolicy")),
            ("sandbox", native.get("sandbox")),
        ):
            if isinstance(value, str) and value:
                settings[key] = value
            elif isinstance(value, dict) and key in ("sandbox", "approval_policy"):
                # A mode name loses writable roots, network grants and granular approvals.
                settings[key] = display_json(value)
        if self._native_controls is not None:
            for key in (
                "goals",
                "wake_on_agent_messages",
                "in_app_local_automation",
                "default_mode_request_user_input",
            ):
                if key in self._native_controls.features:
                    settings[key] = "true" if self._native_controls.features[key] else "false"
        return settings

    async def models(self) -> list[str]:
        state = self._native_controls
        if state is None:
            return []
        await controls.refresh_models(self, state)
        return list(state.models)

    async def select_queued_model(
        self, model: str, on_native_reply: Callable[[str], None],
    ) -> None:
        state = self._native_controls
        if state is None or not self.connected:
            raise UnsupportedCapability("Codex model settings are unavailable")
        async with state.lock:
            def authorize() -> None:
                self.require_permits("settings.update", "send")

            authorize()
            if model == self.model and model in state.models:
                return
            await controls._update_model(
                self, state, {"model": model}, authorize,
                active_root=self.root_id, on_native_reply=on_native_reply,
            )

    def commands_catalog(self) -> list[dict[str, str]]:
        state = self._native_controls
        if state is None:
            return []
        return [
            {
                "name": skill["name"],
                **({"description": skill["description"]} if skill.get("description") else {}),
            }
            for skill in sorted(state.skills.values(), key=lambda item: item["name"])
            if skill["enabled"]
        ]

    @property
    def model(self) -> str:
        return str(self.effective.get("model") or "") if not self.rerouted else ""

    def begin_selection_change(self) -> None:
        self._selection_pending = True
        self._selection = _UnconfirmedSelection()

    def finish_selection_change(self, confirmed: bool) -> None:
        self._selection_pending = False
        if not confirmed:
            self._selection = _UnconfirmedSelection()

    async def inventory_selection(self, budget_ms: int) -> Selection:
        if not self.connected or self._selection_pending or self._selection_reroute is not None:
            return {}
        observed = self._selection
        if not isinstance(observed, _UnconfirmedSelection):
            return observed

        budget = min(100, budget_ms - 50)
        if budget <= 0 or observed.read_started:
            return {}
        if self._selection_read is not None and not self._selection_read.done():
            return {}

        observed.read_started = True
        task = asyncio.create_task(self.client.request(
            "thread/read", {"threadId": self.thread.id, "includeTurns": False}
        ))
        self._selection_read = task
        # Timing out the inventory must not cancel a websocket send and
        # make the eventual native reply appear unsolicited to its reader.
        task.add_done_callback(lambda settled: None if settled.cancelled() else settled.exception())
        done, _ = await asyncio.wait({task}, timeout=budget / 1000)
        if not done or not self.connected or self._selection is not observed or self._selection_pending:
            return {}
        try:
            reply = task.result()
        except (CodexAppServerResponseError, CodexConnectionUnavailable, ProtocolDefect, TimeoutError, OSError):
            return {}
        thread = reply.get("thread") if isinstance(reply, dict) else None
        if not isinstance(thread, dict) or thread.get("id") != self.thread.id:
            return {}
        status = thread.get("status")
        # Persisted settings can be present in the same response with notLoaded.
        if not isinstance(status, dict) or status.get("type") not in ("idle", "active"):
            return {}
        self._selection = selection(thread.get("model"), thread.get("reasoningEffort"))
        return self._selection

    def _observe_settings(self, message: CodexNotification) -> None:
        if message.params.get("threadId") != self.thread.id:
            return
        if message.method == "model/rerouted":
            # A provider-selected safety route has no reproducible launch grant.
            self.rerouted = True
            self._selection = _UnconfirmedSelection()
            turn = message.params.get("turnId")
            self._selection_reroute = turn if isinstance(turn, str) else ""
        elif message.method == "turn/completed" and self._selection_reroute:
            turn = message.params.get("turn")
            if isinstance(turn, dict) and turn.get("id") == self._selection_reroute:
                self._selection_reroute = None
                self._selection = _UnconfirmedSelection()
        elif message.method == "thread/settings/updated":
            values = message.params["threadSettings"]
            if not isinstance(values, dict):
                raise ProtocolDefect("Codex returned invalid native thread settings")
            previous = _codex_standing.policy(self.effective)
            for key in (
                "model",
                "modelProvider",
                "approvalPolicy",
                "approvalsReviewer",
                "cwd",
                "activePermissionProfile",
                "serviceTier",
                "multiAgentMode",
                "collaborationMode",
                "disabledPluginIds",
                "environments",
            ):
                if key in values:
                    self.effective[key] = values[key]
                else:
                    self.effective.pop(key, None)
            self.effective["reasoningEffort"] = values.get("effort")
            self.effective["sandbox"] = values["sandboxPolicy"]
            self._selection = selection(values.get("model"), values.get("effort"))
            if _codex_standing.policy(self.effective) != previous:
                self._standing = _codex_standing.Standing()

    @property
    def connected(self) -> bool:
        return self.client.usable and not self._reader.done()

    def busy(self) -> bool:
        return self.root_id is not None or self.input_blocked()

    def input_blocked(self) -> bool:
        return controls.blocks_input(self)

    @property
    def attachment_types(self) -> tuple[str, ...]:
        state = self._native_controls
        model = state.models.get(self.model, {}) if state is not None else {}
        return IMAGE_TYPES if "image" in model.get("inputModalities", ()) else ()

    def validate_input(self, prompt: ComposedInput, operation: str) -> None:
        if not (prompt.text or prompt.attachments) or any(
            part.kind != "image" or part.media_type not in self.attachment_types
            for part in prompt.attachments
        ):
            raise InvalidAgentRequest("the current Codex model cannot receive this image")
        if operation == "queue":
            encoded_media = sum(
                4 * ((part.path.stat().st_size + 2) // 3) for part in prompt.attachments
            )
            encoded_text = len(json.dumps(prompt.text).encode())
            # Native queue receipts echo inline media in a bounded RPC frame.
            overhead = 4096 + 128 * len(prompt.attachments)
            if encoded_media + encoded_text + overhead > _MAX_MESSAGE_BYTES:
                raise InvalidAgentRequest("Codex queued input exceeds its reply buffer")

    def require_permits(self, *operations: str) -> None:
        if not all(self.permits(operation) for operation in operations):
            raise UnsupportedCapability("Codex operation is unavailable under current settings")
        if controls.blocks_input(self) and any(
            operation in ("send", "steer", "queue", "queue.recall", "goal.inspect", "goal.set", "goal.clear")
            for operation in operations
        ):
            raise UnsupportedCapability("a Codex session operation is in progress")

    async def _materialize_fresh_rollout(self) -> dict[str, Any] | None:
        saved = self.thread.settings.get("thread")
        if (
            not isinstance(saved, dict) or saved.get("id") != self.thread_id
            or not self.review_workspace or saved.get("cwd") != self.review_workspace
            or saved.get("historyMode") != "paginated" or saved.get("ephemeral") is not False
        ):
            return None
        path = saved.get("path")
        if not isinstance(path, str) or not Path(path).is_absolute():
            return None
        try:
            response = await self.thread.read(include_turns=True)
        except CodexAppServerResponseError as error:
            # The native owner persists a paginated rollout before full hydration.
            if (error.method, error.code, error.detail) != ("thread/read", -32601, "list_turns is not supported yet"):
                raise
        else:
            observed = response.get("thread") if isinstance(response, dict) else None
            if not isinstance(observed, dict) or any(observed.get(key) != saved[key] for key in ("id", "cwd", "path")):
                return None
        rollout = Path(path)
        with suppress(OSError):
            if rollout.is_file() and rollout.stat().st_size:
                return saved
        return None

    async def _persist_fresh_grant(self, rollout: Path, modes: dict[str, str]) -> bool:
        policy = self.effective["approvalPolicy"]
        reviewer = self.effective["approvalsReviewer"]
        active = self.effective["activePermissionProfile"]
        expected_active = {"id": active["id"]} if active is not None else None
        cwd = self.review_workspace
        roots = [cwd, *self.launch_writable_roots]
        try:
            with rollout.open("rb") as stream:
                stream.seek(0, os.SEEK_END)
                # A same-policy update writes the native settings record without
                # emitting a change notification or altering the permission profile.
                await self.client.request("thread/settings/update", {
                    "threadId": self.thread_id, "approvalPolicy": policy, "approvalsReviewer": reviewer,
                })
                line = stream.readline(_MAX_MESSAGE_BYTES)
                if not line.endswith(b"\n") or not os.path.samestat(os.fstat(stream.fileno()), rollout.stat()):
                    return False
            record = json.loads(line)
        except (OSError, ValueError):
            return False
        if not isinstance(record, dict) or record.get("type") != "event_msg":
            return False
        event = record.get("payload")
        if not isinstance(event, dict) or (event.get("type"), event.get("thread_id")) != ("thread_settings_applied", self.thread_id):
            return False
        settings = event.get("thread_settings")
        if (
            not isinstance(settings, dict) or settings.get("approval_policy") != policy
            or settings.get("approvals_reviewer") != reviewer or settings.get("active_permission_profile") != expected_active
            or settings.get("cwd") != cwd or settings.get("runtime_workspace_roots") != roots
            or not isinstance(mode := settings.get("collaboration_mode"), dict) or mode.get("mode") != modes["interaction"]
            or self.delegation_modes() != modes
        ):
            return False
        sandbox = settings.get("permission_profile")
        if modes["permission"] == "Full access":
            return sandbox == {"type": "disabled"}
        if (
            not isinstance(sandbox, dict) or sandbox.get("type") != "managed" or sandbox.get("network") != "restricted"
            or not isinstance(files := sandbox.get("file_system"), dict) or files.get("type") != "restricted"
            or not isinstance(entries := files.get("entries"), list)
            or any(not isinstance(entry, dict) or entry.get("access") not in ("read", "write") for entry in entries)
        ):
            return False
        writable = [entry.get("path") for entry in entries if entry["access"] == "write"]
        if modes["permission"] == "Supervised":
            return not writable
        expected = [{"type": "path", "path": root} for root in roots]
        expected += [{"type": "special", "value": {"kind": kind}} for kind in ("slash_tmp", "tmpdir")]
        return len(writable) == len(expected) and all(path in writable for path in expected)

    async def prepare_restart(self) -> None:
        state = self._native_controls
        turn = self._active.get(self.root_id or "")
        if state is None or not self.connected or self.input_blocked():
            raise UnsupportedCapability("Codex is unavailable for restart")
        async with state.lock:
            saved = await controls.thread_membership(
                self.client, self.thread_id, archived=False, sources=CODEX_THREAD_SOURCES
            )
            if saved is None and state.paginated and state.fresh_rollout:
                saved = await self._materialize_fresh_rollout()
            if not isinstance(saved, dict) or saved.get("id") != self.thread_id or saved.get("cwd") != self.review_workspace:
                raise UnsupportedCapability("Codex conversation is not saved here", reason="conversation_not_saved")
            queue = await self.client.request("thread/queue/list", {"threadId": self.thread_id, "limit": 1})
            if not isinstance(queue, dict) or not isinstance(queue.get("data"), list):
                raise ProtocolDefect("Codex did not report its native queue")
            if queue["data"] or any(not admission.observed for admission in self._waiting.values()):
                raise UnsupportedCapability("Codex input is still being admitted", reason="unsettled_input")
            if any(active is not turn for active in self._active.values()):
                raise UnsupportedCapability("Another Codex turn is still active", reason="work_pending")
            if turn and self.root_id == turn.id:
                async with asyncio.timeout(8):
                    try:
                        await self.act("work.stop", turn.id, {})
                    except AgentRuntimeError as error:
                        if error.code != "turn_ended_before_stop":
                            raise
                    outcome = await asyncio.shield(turn.done)
                if outcome.state == "unknown":
                    raise ProtocolDefect("Codex did not confirm that the selected turn ended")
                if self._active:
                    if outcome.state == "interrupted":
                        raise IncompleteNativeAction(turn.id, partial=True)
                    raise UnsupportedCapability("Another Codex turn is still active", reason="work_pending")

    async def refresh_restart_catalog(self, executable: Path) -> None:
        state = self._native_controls
        if state is None:
            raise UnsupportedCapability("Codex extension discovery is unavailable")
        environment = {k: v for k, v in os.environ.items() if k not in LAUNCH_ENVIRONMENT}
        async with CodexAppServerClient(CodexAppServerConfig(
            endpoint=CodexStdioEndpoint(executable, environment),
            request_policy="observe_only",
            experimental_api=True,
        )) as client:
            state.skills = await controls.read_skills(client, self.review_workspace, reload=True)

    async def retire_if_idle(self) -> bool:
        if self.client.draining:
            return await self.client.drain_managed()
        if (
            self._active
            or self._waiting
            or self._requests
            or controls.blocks_input(self)
            or not self.connected
        ):
            return False
        queue = await self.client.request(
            "thread/queue/list", {"threadId": self.thread.id, "limit": 1}
        )
        if not isinstance(queue, dict) or not isinstance(queue.get("data"), list):
            raise ProtocolDefect("Codex returned invalid queue custody before retirement")
        if (
            queue["data"]
            or self._active
            or self._waiting
            or self._requests
            or controls.blocks_input(self)
        ):
            return False
        self.require_permits("session.retire")
        drained = await self.client.drain_managed()
        if drained:
            await asyncio.shield(self._reader)
        return drained

    async def close_selected(self) -> bool:
        # Managed launches always have one dedicated app-server. Interrupt
        # only its selected turn, then wait for the owning parent to reap it.
        if root := self.root_id:
            with suppress(CodexAppServerResponseError, AgentRuntimeError, AgentRuntimeDefect, OSError, TimeoutError):
                async with asyncio.timeout(0.1):
                    await self.client.request("turn/interrupt", {"threadId": self.thread.id, "turnId": root})
        if not await self.client.drain_managed():
            raise ProtocolDefect("The owned Codex app-server exit was not confirmed")
        return True

    async def run(
        self, text: Input, admitted: Callable[..., None], action: str | None = None
    ) -> Outcome:
        return await self._send("direct", text, action or str(uuid4()), admitted)

    async def initialize_project(
        self,
        args: dict[str, Any],
        action: str,
        on_native_reply: Callable[[str], None],
        *,
        preset_target: str = "",
    ) -> tuple[str, str, str]:
        state = self._native_controls
        if state is None:
            raise UnsupportedCapability("Codex controls have not been discovered")
        async with state.lock:
            environments = self.effective.get("environments")
            if environments is not None and (
                not isinstance(environments, list)
                or not environments
                or any(
                    not isinstance(environment, dict) or environment.get("environmentId") != "local"
                    for environment in environments
                )
            ):
                raise UnsupportedCapability("Project initialization requires local Codex tools")
            path = _project_init.selected_file(args, self.review_workspace, "AGENTS.md")
            native = await controls._require_idle(self)
            if native.get("cwd") != str(path.parent):
                raise UnsupportedCapability("Codex reported a different project folder")
            if preset_target:
                await controls.validate_project_init_preset(self, preset_target)
            before = _project_init.instructions(path)
            item = ""

            def admitted(_root: str, native: str, *, steered: bool = False) -> None:
                nonlocal item
                if steered:
                    raise ProtocolDefect("Codex attached project initialization to another turn")
                item = native
                on_native_reply(native)

            state.blocks_input = True
            try:
                # This is the pinned TUI's /init asset and ordinary user-turn placement.
                prompt = (
                    Path(__file__).with_name("_codex_init_prompt.md").read_text(encoding="utf-8")
                )
                outcome = await self._send(
                    "direct",
                    prompt,
                    action,
                    admitted,
                    init_cwd=str(path.parent),
                    init_preset=bool(preset_target),
                )
                if self.review_workspace != str(path.parent):
                    raise ProtocolDefect("Codex changed projects during initialization")
                return _project_init.readback(path, before, outcome, item)
            finally:
                state.blocks_input = False

    async def compact_boundary(self, action: str) -> str | None:
        # The native compact request accepts a thread id only. Its archived turns cannot
        # distinguish this action from a different manual or automatic compaction.
        return None

    async def compact(
        self, action: str, instructions: str, completed: Callable[[str, str], None]
    ) -> None:
        if instructions:
            raise UnsupportedCapability(
                "Codex compaction accepts no instructions",
                reason="compaction_instructions_unsupported",
            )
        await controls.apply(self, "thread.compact", self.thread_id, {}, compacted=completed)

    async def enqueue(self, text: Input, action: str, admitted: Callable[..., None]) -> Outcome:
        return await self._send("queue", text, action, admitted)

    async def _send(
        self,
        mode: str,
        text: Input,
        action: str,
        admitted: Callable[..., None],
        *,
        init_cwd: str | None = None,
        init_preset: bool = False,
    ) -> Outcome:
        def check_write() -> None:
            try:
                self.check_input_owner(action, "queue" if mode == "queue" else "send")
            except UnsupportedCapability as error:
                if recorded.queue_id:
                    # queue/add already reached the provider. Only observe its original receipt.
                    raise ProtocolDefect("The held native input can no longer be started") from error
                raise
            if init_cwd is not None:
                self.require_permits(_project_init.OPERATION)
                if init_preset:
                    self.require_permits(_project_init.PRESET_GRANT)
                if (
                    self.review_workspace != init_cwd
                    or self.root_id
                    or self._waiting.keys() != {action}
                ):
                    raise UnsupportedCapability(
                        "Codex work or project changed before initialization"
                    )
            elif mode == "queue":
                self.require_permits("queue")
                if isinstance(text, ComposedInput):
                    self.validate_input(text, "queue")
                require_input(self.permits, "queue", text)
                # A queued submission starts a new turn. A veto in the current
                # turn cannot have been caused by this input.
                recorded.previous_turn = self.root_id
            else:
                self.require_permits("send", "steer")
                self._check_direct_input(text, action, steering=False)
                require_input(self.permits, "send", text)
                # A new automatic root can win after the last idle observation.
                require_input(self.permits, "steer", text)

        marker = action if mode == "direct" else None
        params: dict[str, Any] = {
            "threadId": self.thread.id,
            "clientUserMessageId": action,
            **({"additionalContext": text.additional_context}
               if mode != "queue" and isinstance(text, ComposedInput) and text.additional_context else {}),
            "input": (
                await asyncio.to_thread(_native_input, text, inline_images=True)
                if mode == "queue" and isinstance(text, ComposedInput)
                else _native_input(text)
            ),
        }
        self.check_input_owner(action, "queue" if mode == "queue" else "send")
        with self._expect(
            action, text, queued=mode == "queue", project_init=init_cwd is not None
        ) as recorded:
            queue_turn = ""
            try:
                if mode == "queue":
                    reply = await self.client.request(
                        "thread/queue/add", params, on_write=check_write
                    )
                    entry = reply.get("queuedSubmission") if isinstance(reply, dict) else None
                    if (
                        not isinstance(entry, dict)
                        or entry.get("clientUserMessageId") != action
                        or not isinstance(entry.get("id"), str)
                        or _native_digest(entry.get("input"), text) != composed_digest(text)
                    ):
                        raise ProtocolDefect("Codex did not identify the queued submission")
                    recorded.queue_id = entry["id"]
                    # Codex holds its queue after an interruption, including new
                    # entries. The unpaused app queue authorized this exact item.
                    if (
                        self._last_turn.get(self.thread_id, {}).get("state") == "interrupted"
                        and not self.root_id and recorded.observed is None and recorded.recall is None
                    ):
                        try:
                            started = await self.client.request(
                                "thread/queue/start",
                                {"threadId": self.thread.id, "queuedSubmissionId": entry["id"]},
                                on_write=check_write,
                            )
                        except CodexAppServerResponseError as error:
                            # A competing active turn retains the identified input.
                            # A missing item can already have its own native binding.
                            if not (error.code == -32600 and error.detail == "thread already has an active or pending turn") and not (
                                recorded.observed or await self.delivery_position(action, text)
                            ):
                                raise ProtocolDefect("Codex did not confirm starting its held queue item") from None
                        else:
                            turn = started.get("turn") if isinstance(started, dict) else None
                            if not isinstance(turn, dict) or not isinstance(turn.get("id"), str) or not turn["id"]:
                                raise ProtocolDefect("Codex did not identify the resumed queued turn")
                            queue_turn = turn["id"]
                    native = None
                else:
                    reply = await self.client.request(
                        "turn/start",
                        {
                            **params,
                            "rootTurnId": marker,
                        },
                        # turn/start may steer an automatic root even after an idle sample.
                        on_write=check_write,
                    )
                    native = reply.get("turn") if isinstance(reply, dict) else None
                    if (
                        not isinstance(native, dict)
                        or not isinstance(native.get("id"), str)
                        or not isinstance(native.get("rootTurnId"), str)
                    ):
                        raise ProtocolDefect("Codex did not identify the receiving turn")
            except CodexAppServerResponseError as error:
                if (
                    isinstance(error.data, dict)
                    and error.data.get("codexErrorInfo") == "contextWindowExceeded"
                ):
                    return Outcome("failed", "capacity_refused")
                if error.code in (-32600, -32602):
                    return Outcome("failed", "provider_refused")
                raise ProtocolDefect("Codex did not establish the submitted turn") from None
            binding = await self._binding(action, recorded, native["id"] if native else queue_turn)
            if binding is None:
                if recorded.recall == "recalled":
                    return Outcome("interrupted", "queue_recalled")
                return Outcome("unknown", "input_receipt_missing")
            turn_id, item = binding
            if queue_turn and turn_id != queue_turn:
                raise ProtocolDefect("Codex bound the held item to a different turn")
            if native is not None:
                if turn_id != native["id"]:
                    raise ProtocolDefect("Codex returned conflicting native turn and item bindings")
                if native["rootTurnId"] != marker:
                    admitted(turn_id, item, steered=True)
                else:
                    admitted(turn_id, item)
            else:
                admitted(turn_id, item)
            if recorded.observed is not None:
                return await asyncio.shield(recorded.observed[0].done)
            return await self.result_for_turn(turn_id)

    @contextmanager
    def _expect(
        self, action: str, text: Input, *, queued: bool = False, project_init: bool = False
    ):
        if action in self._waiting:
            raise ValueError("action already dispatched")
        if (
            not self.connected
            or self.client.draining
            or (not project_init and controls.blocks_input(self))
        ):
            raise UnsupportedCapability("Codex is unavailable for new input")
        pending = self._waiting[action] = _Admission(text, queued)
        try:
            yield pending
        finally:
            self._waiting.pop(action)

    async def _binding(self, action: str, pending: _Admission, root: str) -> tuple[str, str] | None:
        while True:
            if pending.observed is not None:
                turn, item = pending.observed
                return turn.id, item
            if pending.recall == "recalled":
                return None
            if not self.connected:
                raise ProtocolDefect("Codex stopped before recording the accepted input")
            await pending.changed.wait()
            pending.changed.clear()
            if pending.observed is not None or pending.recall == "recalled":
                continue
            if not pending.needs_receipt_check:
                continue
            if root and root not in pending.ended_turns:
                pending.ended_turns.clear()
                continue
            # An interrupt or prompt hook can finish a turn before its input is recorded.
            # A queue-change notice alone identifies neither an input nor a turn.
            if not root:
                typed = pending.text if isinstance(pending.text, ComposedInput) else None
                if await self.queued_item(action, composed_digest(pending.text), typed):
                    continue
                info = await self.client.request(
                    "thread/read", {"threadId": self.thread.id, "includeTurns": False}
                )
                current = info.get("thread") if isinstance(info, dict) else None
                status = current.get("status") if isinstance(current, dict) else None
                if not isinstance(status, dict) or not isinstance(status.get("type"), str):
                    raise ProtocolDefect("Codex did not identify the current queue state")
                if status["type"] == "active":
                    continue
            bound = await self.delivery_position(action, pending.text, root=root)
            if pending.observed is None:
                return bound

    async def steer(self, text: Input, action: str) -> tuple[str, str] | None:
        return await self.steer_exact(text, action, self.root_id or "")

    async def steer_exact(self, text: Input, action: str, expected: str) -> tuple[str, str] | None:
        if not expected or expected != self.root_id:
            return None

        def check_write() -> None:
            self.check_input_owner(action, "steer")
            self.require_permits("steer")
            if self.root_id != expected:
                raise UnsupportedCapability("Codex cannot steer the selected turn")
            self._check_direct_input(text, action, steering=True)

        self.check_input_owner(action, "steer")
        with self._expect(action, text) as recorded:
            try:
                result = await self.client.request(
                    "turn/steer",
                    {
                        "threadId": self.thread.id,
                        "expectedTurnId": expected,
                        "clientUserMessageId": action,
                        **({"additionalContext": text.additional_context}
                           if isinstance(text, ComposedInput) and text.additional_context else {}),
                        "input": _native_input(text),
                    },
                    on_write=check_write,
                )
            except CodexAppServerResponseError as error:
                if error.code in (-32600, -32602):
                    return None
                raise ProtocolDefect("Codex did not confirm steering") from None
            if not isinstance(result, dict) or result.get("turnId") != expected:
                raise ProtocolDefect("Codex did not identify the steered turn")
            binding = await self._binding(action, recorded, expected)
            if binding is None:
                raise AgentRuntimeError(
                    "Codex ended the turn before retaining the acknowledged steer",
                    code="input_receipt_missing",
                )
            if binding[0] != expected:
                raise ProtocolDefect("Codex recorded the steer on a different turn")
            return binding

    async def interrupt(self, expected: str | None = None) -> None:
        turn = self.root_id
        if expected and expected != turn:
            raise ValueError("turn ended")
        if turn:
            try:
                await self.client.request(
                    "turn/interrupt",
                    {"threadId": self.thread.id, "turnId": turn},
                    on_write=lambda: self.require_permits("work.stop"),
                )
            except CodexAppServerResponseError as error:
                if expected and error.code == -32602:
                    raise ValueError("turn ended") from None
                raise

    def _input_binding(self, item: dict[str, Any], mode: str | None = None) -> str:
        # Legacy history replaces live item UUIDs with positional labels.
        # The native echo persists in both views and identifies this input.
        mode = mode or self._history_mode(self.thread_id)
        if mode == "legacy":
            return "client:" + item["clientId"]
        if mode == "paginated":
            return item["id"]
        raise ProtocolDefect("Codex did not identify the input's history format")

    async def _history_items(
        self, thread: str, root: str, *, chronological: bool = False, mode: str | None = None
    ) -> AsyncIterator[tuple[str, dict[str, Any], int | None]]:
        mode = mode or self._history_mode(thread)
        if mode is None:
            raise ProtocolDefect("Codex did not identify this thread's history format")
        full = mode == "legacy"
        if full and root:
            found = await self._turn_info(thread, root, full=True)
            if found is not None:
                for item in found["items"] if chronological else reversed(found["items"]):
                    yield root, item, None
            return
        params: dict[str, Any] = {"threadId": thread, "sortDirection": "desc"}
        if full:
            params.update(itemsView="full", limit=1)
        else:
            if root:
                params["turnId"] = root
            if chronological:
                params.update(sortDirection="asc", limit=8)
            else:
                params.update(limit=16, deferOutput={"commandExecution": True, "mcpToolCall": True})
        cursor = None
        while True:
            try:
                page = await self.client.request(
                    "thread/turns/list" if full else "thread/items/list",
                    {**params, "cursor": cursor},
                )
            except CodexAppServerResponseError as error:
                if error.is_unmaterialized_history(thread):
                    return
                raise
            if not isinstance(page, dict) or not isinstance(page.get("data"), list):
                raise ProtocolDefect("Codex returned invalid item history")
            for entry in page["data"]:
                if full:
                    turn = entry["id"]
                    if root and turn != root:
                        continue
                    if entry.get("itemsView") != "full" or not isinstance(entry.get("items"), list):
                        raise ProtocolDefect("Codex returned an incomplete full-history turn")
                    started = entry.get("startedAt")
                    stamp = started * 1000 if type(started) is int else None
                    try:
                        turn_uuid = UUID(turn)
                    except ValueError:
                        pass
                    else:
                        if turn_uuid.version == 7:
                            stamp = turn_uuid.int >> 80
                    for item in entry["items"] if chronological else reversed(entry["items"]):
                        yield turn, item, stamp
                    if root:
                        return
                else:
                    turn = entry["turnId"]
                    if root and turn != root:
                        raise ProtocolDefect("Codex returned an item from a different turn")
                    stamp = entry.get("startedAtMs") or entry.get("completedAtMs")
                    yield turn, entry["item"], stamp if type(stamp) is int else None
            cursor = page.get("nextCursor")
            if not cursor:
                return

    async def prior_inputs(
        self, _home: Path, account: str, threads: dict[str, InputBindings], _project: str | None
    ) -> tuple[list[TimedInput], bool]:
        from ._retained_conversations import codex_rows

        catalog = await codex_rows(self.client, account, "", "", "", included_threads=set(threads))
        matches: list[TimedInput] = []
        partial = catalog["truncated"] or bool(catalog["partialReasons"])
        for row in catalog["conversations"]:
            thread = row["conversation"]["thread"]
            actions = threads[thread].copy()
            mode = self._history_mode(thread)
            if mode is None:
                info = await self.client.request(
                    "thread/read", {"threadId": thread, "includeTurns": False}
                )
                native = info.get("thread") if isinstance(info, dict) else None
                if not isinstance(native, dict) or native.get("id") != thread:
                    raise ProtocolDefect("Codex returned a different conversation")
                mode = native.get("historyMode")
                if mode not in ("legacy", "paginated"):
                    partial = True
                    continue
            count = 0
            async for turn, item, stamp in self._history_items(thread, "", mode=mode):
                if (
                    item.get("type") == "userMessage"
                    and isinstance(action := item.get("clientId"), str)
                    and (binding := actions.get(action)) is not None
                ):
                    if binding.root == turn and binding.item == self._input_binding(item, mode):
                        actions.pop(action)
                        if text := native_input_text(item.get("content")):
                            if stamp is None or (mode == "legacy" and binding.steered):
                                partial |= binding.observed_at_ms is None
                                stamp = binding.observed_at_ms or stamp
                            matches.append((stamp or 0, text))
                        if not actions:
                            break
                count += 1
                if count >= 192:
                    partial = True
                    break
        return sorted(matches, key=lambda item: item[0], reverse=True), partial

    async def delivery_position(
        self, action: str, text: Input | None = None, root: str = ""
    ) -> tuple[str, str] | None:
        async for turn, item, _stamp in self._history_items(self.thread.id, root):
            if item.get("type") != "userMessage" or item.get("clientId") != action:
                continue
            if text is not None and _native_digest(item.get("content"), text) != composed_digest(
                text
            ):
                raise ProtocolDefect("Codex did not retain the requested input binding")
            return turn, self._input_binding(item)
        return None

    async def accepted_item(self, action: str, root: str) -> str:
        match = await self.delivery_position(action, root=root) if root else None
        return match[1] if match else ""

    async def queued_item(
        self, action: str, payload_sha256: str, expected: ComposedInput | None = None
    ) -> str | None:
        found = None
        cursor = None
        while True:
            # Each inline image submission can fill one native reply frame.
            page = await self.client.request(
                "thread/queue/list", {"threadId": self.thread.id, "cursor": cursor, "limit": 1}
            )
            if not isinstance(page, dict) or not isinstance(page.get("data"), list):
                raise ProtocolDefect("Codex returned an invalid queue page")
            for entry in page["data"]:
                if entry.get("clientUserMessageId") != action:
                    continue
                if _native_digest(entry.get("input"), expected) != payload_sha256 or not isinstance(
                    entry.get("id"), str
                ):
                    raise ProtocolDefect("Codex returned a different queued submission")
                if found is not None:
                    raise ProtocolDefect("Codex returned ambiguous queue custody for one input")
                found = entry["id"]
            next_cursor = page.get("nextCursor")
            if next_cursor is None:
                return found
            if not isinstance(next_cursor, str) or not next_cursor or next_cursor == cursor:
                raise ProtocolDefect("Codex returned an invalid queue cursor")
            cursor = next_cursor

    async def recall_queued(
        self, action: str, payload_sha256: str, expected: ComposedInput | None = None
    ) -> str | None:
        self.require_permits("queue.recall")
        pending = self._waiting.get(action)
        dispatched = False
        deleted = None

        def check_write() -> None:
            nonlocal dispatched
            self.require_permits("queue.recall")
            dispatched = True

        try:
            native = await self.queued_item(action, payload_sha256, expected)
            if native is None:
                return None
            if pending and (
                composed_digest(pending.text) != payload_sha256
                or (pending.queue_id is not None and pending.queue_id != native)
            ):
                raise ProtocolDefect("Codex returned different custody for the pending input")
            reply = await self.client.request(
                "thread/queue/delete",
                {"threadId": self.thread.id, "queuedSubmissionId": native},
                on_write=check_write,
            )
            if not isinstance(reply, dict) or type(reply.get("deleted")) is not bool:
                raise ProtocolDefect("Codex did not confirm queue removal")
            deleted = reply["deleted"]
            if deleted and pending and pending.observed:
                raise ProtocolDefect("Codex both consumed and removed this queued input")
            return native if deleted else None
        except UnsupportedCapability:
            raise
        except Exception as error:
            if dispatched:
                raise
            raise RecallNotSent() from error
        finally:
            if dispatched and deleted is not False and pending and not pending.observed:
                pending.recall = "recalled" if deleted else "unknown"
                pending.changed.set()

    async def _turn_info(
        self, thread: str, root: str, *, full: bool = False
    ) -> dict[str, Any] | None:
        async def read(cursor: str | None, limit: int, view: str) -> dict[str, Any]:
            page = await self.client.request(
                "thread/turns/list",
                {
                    "threadId": thread,
                    "itemsView": view,
                    "sortDirection": "desc",
                    "limit": limit,
                    "cursor": cursor,
                },
            )
            if not isinstance(page, dict) or not isinstance(page.get("data"), list):
                raise ProtocolDefect("Codex returned an invalid turn page")
            return page

        cursor = None
        try:
            while True:
                page = await read(cursor, 100, "notLoaded")
                for index, turn in enumerate(page["data"]):
                    if turn["id"] != root:
                        continue
                    if not full:
                        return turn
                    # Older histories have no single-turn read. Ask for the native
                    # cursor immediately before this turn, then load only its items.
                    if index:
                        cursor = (await read(cursor, index, "notLoaded")).get("nextCursor")
                        if not cursor:
                            return None
                    selected = (await read(cursor, 1, "full"))["data"]
                    if not selected or selected[0]["id"] != root:
                        return None
                    turn = selected[0]
                    if turn.get("itemsView") != "full" or not isinstance(turn.get("items"), list):
                        raise ProtocolDefect("Codex returned an incomplete full-history turn")
                    return turn
                cursor = page.get("nextCursor")
                if not cursor:
                    return None
        except CodexAppServerResponseError as error:
            if error.is_unmaterialized_history(thread):
                return None
            raise

    async def delivery_status(
        self, action: str, root: str, expected: ComposedInput | None = None
    ) -> str | None:
        turn = await self._turn_info(self.thread.id, root)
        marker = turn.get("rootTurnId") if turn else None
        if not isinstance(marker, str) or not marker:
            return None
        return "accepted" if marker == action else "steered"

    async def result_for_turn(self, root: str) -> Outcome:
        if root in self._active:
            return await asyncio.shield(self._active[root].done)
        turn = await self._turn_info(self.thread.id, root)
        if turn is None:
            return Outcome("unknown", "provider_history_missing")
        if turn.get("status") == "inProgress":
            if root not in self._active:
                raise ProtocolDefect("Codex has no observed live turn for this result")
            return await asyncio.shield(self._active[root].done)
        plan = ""
        async for _turn, item, _stamp in self._history_items(self.thread.id, root):
            if _message(item) == "final":
                outcome = _outcome(turn, item["text"])
                if outcome.reason != "no_final_answer":
                    return outcome
            if not plan and item["type"] == "plan":
                plan = item["text"]
        return _outcome(turn, "", completed_plan=plan)

    async def _receive(self) -> None:
        try:
            while True:
                message = await self.client.next_message()
                params = message.params
                if isinstance(message, CodexServerRequest):
                    if message.request_id in self._requests:
                        continue
                    if message.kind == "permission":
                        if (
                            params.get("threadId") == self.thread_id
                            and params.get("turnId") == self._standing.turn
                            and message.method in (
                                "item/commandExecution/requestApproval",
                                "item/fileChange/requestApproval",
                            )
                        ):
                            self._standing.requested(params, message.request_id)
                        turn = self._active.get(str(params.get("turnId")))
                        item = turn.items.get(str(params.get("itemId"))) if turn else None
                        task = asyncio.create_task(
                            self._answer(message, item.get("changes") if item else None)
                        )
                    else:
                        self._record_request(message)
                        continue
                    self._requests[message.request_id] = task
                    task.add_done_callback(
                        lambda result, id_=message.request_id: self._request_done(id_, result)
                    )
                    continue
                completed = params.get("turn")
                if message.method == "turn/completed" and params.get("threadId") == self.thread_id and isinstance(completed, dict):
                    turn = completed.get("id")
                    await asyncio.gather(
                        *(task for task, owner in self.app_captures.items() if owner == turn),
                        return_exceptions=True,
                    )
                    asking = self._active.get(turn) if isinstance(turn, str) else None
                    if (
                        asking and asking.completed_questions and not asking.scope.partial_history
                        and completed.get("status") == "completed" and self._history_mode(self.thread_id) == "legacy"
                        and self.view.history and self.view.history.native == self.thread_id
                    ):
                        try:
                            snapshot = await self._turn_info(self.thread_id, asking.id, full=True)
                            if snapshot:
                                self._bind_question_positions(asking, snapshot, self.view.history)
                        except (CodexAppServerResponseError, ProtocolDefect):
                            self.view.note_gap("native_window_unavailable")
                self._observe_settings(message)
                self._event(message.method, params, record=message)
                if message.method == "item/completed" and isinstance(
                    item := params.get("item"), dict
                ):
                    source = params.get("threadId")
                    if (
                        (
                            source == self.thread.id
                            or isinstance(source, str)
                            and source in self.client.children
                        )
                        and item.get("type") == "subAgentActivity"
                        and isinstance(child := item.get("agentThreadId"), str)
                    ):
                        try:
                            await self._child_activity(child, item["kind"])
                        except CodexAppServerResponseError:
                            # A failed child-history read must not discard the root's input receipts.
                            self.view.note_gap("native_window_unavailable")
        except (
            AgentRuntimeError,
            AgentRuntimeDefect,
            OSError,
            ValueError,
            KeyError,
            TypeError,
        ) as error:
            if not self.client.draining:
                self.view.note_gap("provider_connection_lost")
                self._show_output(f"codex connection stopped · {type(error).__name__}")
        finally:
            try:
                for request_id in list(self._ledger_requests):
                    self._close_request(request_id, "unknown")
                self._settle_ledger_events()
                for turn in self._active.values():
                    self._settle_items(turn, "unknown")
            finally:
                for pending in self._waiting.values():
                    pending.changed.set()
                for turn in self._active.values():
                    if not turn.done.done():
                        turn.done.set_result(Outcome("unknown", "provider_lost"))
                        if turn.thread == self.thread_id and turn.id == self.root_id:
                            self.view.observe_run(self.thread_id, turn.id, "disconnected")

    @staticmethod
    def _bind_question_positions(turn: _Turn, snapshot: dict, history: AppHistory) -> None:
        # Legacy replay replaces native call ids with item-N. Match the entire ordered
        # question sequence of the observed turn, then pin positions to that immutable cut.
        if snapshot.get("id") != turn.id or turn.thread != history.native:
            return
        archived = [
            (fields, item["id"], cutoff)
            for item, cutoff in _legacy_passage_items(snapshot)
            if isinstance(fields := _message(item), list)
        ]
        if [fields for fields, _, _ in archived] != [
            row["messageQuestion"]["fields"] for row in turn.completed_questions.values()
        ]:
            return
        if len({item for _, item, _ in archived}) != len(archived):
            return
        with history.db:
            for live_id, (_, item, cutoff) in zip(turn.completed_questions, archived, strict=True):
                if cutoff and cutoff.startswith("legacy-turn:"):
                    history.bind_question_position(turn.id, live_id, item, cutoff)

    def _request_done(self, request_id: CodexRequestId, task: asyncio.Task[None]) -> None:
        if self._requests.get(request_id) is task:
            self._requests.pop(request_id)
        if not task.cancelled() and task.exception() is not None:
            self._show_output("codex decision failed · connection closed")
            self._reader.cancel()

    def _show_output(
        self, text: str, work_id: str = "",
    ) -> None:
        self.view.observe_output("codex", self.thread_id, work_id, visible_text(text))

    def _ledger_row(
        self,
        thread: str,
        turn: str,
        kind: str,
        ident: str,
        text: str,
        step: dict,
        raw: bytes = b"",
        *,
        export_only: bool = False,
    ) -> dict[str, Any]:
        row = block(
            "codex", thread, turn or thread, "ledger/" + ident, "ledger/" + kind,
            ident if export_only else None, text,
        )
        row["role"] = "step"
        row["source"]["appOnly"] = True
        row["source"]["exportOnly" if export_only else "displayOnly"] = True
        row["step"] = {"id": row["id"], "actor": {"kind": "harness"}, **step}
        if thread != self.thread_id:
            row["workId"] = thread
        elif turn:
            row["workId"] = turn
        row = in_conversation(row, self.thread_id)
        self.view.observe(row, retain=True, rendered=True, raw=raw or None)
        return row

    def _record_event(self, message: CodexNotification, *, terminal_note: str | None = None) -> None:
        method, params = message.method, message.params
        if method in CODEX_EXCLUSIONS:
            return
        thread = params.get("threadId")
        if isinstance(native := params.get("thread"), dict) and method == "thread/started":
            thread = native.get("id")
        if thread is None and method in ("warning", "deprecationNotice", "configWarning"):
            thread = self.thread_id
        if (
            not isinstance(thread, str)
            or thread != self.thread_id
            and thread not in self.client.children
        ):
            return
        turn = params.get("turnId")
        if isinstance(native := params.get("turn"), dict):
            turn = native.get("id")
        turn = turn if isinstance(turn, str) else ""
        active = self._active.get(turn)
        ident, text, step, export_only = codex_event(
            method, params, live_turn=active is not None and active.thread == thread,
            root=thread == self.thread_id, terminal_note=terminal_note,
        )
        family = ident.partition("/")[0] if "/" in ident else method
        if method == "item/mcpToolCall/progress":
            ident = self.view.observation_id("mcp-progress")
        elif not ident:
            # Identical provider snapshots of this event join one row. A changed
            # wire payload, including its emission timestamp, is a new occurrence.
            ident = sha256(message.raw or display_json(params).encode()).hexdigest()
        if "at" not in step:
            step["at"] = _codex_at(message.emitted_at_ms)
        row = self._ledger_row(thread, turn, family, ident, text, step, message.raw, export_only=export_only)
        key = thread, turn, ident
        if step["state"] == "running":
            self._ledger_running[key] = row
        else:
            self._ledger_running.pop(key, None)

    def _settle_ledger_events(self, scope: tuple[str, str] | None = None) -> None:
        for key in list(self._ledger_running):
            if scope is None or key[:2] == scope:
                row = self._ledger_running.pop(key)
                row["step"] = {**row["step"], "state": "unknown"}
                self.view.observe(row, retain=True, rendered=True)

    def _record_request(self, request: CodexServerRequest) -> None:
        params = request.params
        thread = params.get("threadId")
        if (
            not isinstance(thread, str)
            or thread != self.thread_id
            and thread not in self.client.children
        ):
            return
        turn = params.get("turnId")
        ident = f"request/{sha256(request.raw).hexdigest()}"
        verb, name = {
            "item/commandExecution/requestApproval": ("run", "command approval"),
            "item/fileChange/requestApproval": ("edit", "file change approval"),
            "item/permissions/requestApproval": ("sys", "permission approval"),
            "item/tool/requestUserInput": ("ask", "question"),
            "mcpServer/elicitation/request": ("call", "tool request"),
            "item/tool/call": ("call", "tool call"),
        }.get(request.method, ("other", request.method))
        detail = params.get("command") or params.get("reason") or params.get("message")
        text = name + (f"\n{detail}" if isinstance(detail, str) and detail else "")
        obj = params.get("command") or params.get("serverName") or params.get("tool")
        object_line = visible_text(obj.split("\n", 1)[0])[:160] if isinstance(obj, str) else name
        pending = request.kind == "permission"
        row = self._ledger_row(
            thread,
            turn if isinstance(turn, str) else "",
            "request",
            ident,
            text,
            {
                "verb": verb,
                "object": object_line,
                "state": "running" if pending else "unknown",
                "at": _codex_at(params.get("startedAtMs")),
                **({"requestId": display_json(request.request_id)} if pending else {}),
            },
            request.raw,
        )
        if pending:
            self._ledger_requests[request.request_id] = row

    def _close_request(self, request_id: CodexRequestId, state: State) -> dict[str, Any] | None:
        if (row := self._ledger_requests.pop(request_id, None)) is not None:
            row["step"] = {**row["step"], "state": state}
            row["step"].pop("requestId", None)
            self.view.observe(row, retain=True, conversation=self.thread_id, rendered=True)
        return row

    def _observe_hook(self, thread: str, params: dict[str, Any], *, completed: bool) -> None:
        run = params["run"]
        if (
            completed
            and run["eventName"] == "userPromptSubmit"
            and run["status"] in ("stopped", "blocked")
            and (turn := self._active.get(params.get("turnId") or ""))
            and turn.thread == thread
        ):
            turn.input_vetoed = True
        handler = (thread, run["id"])
        entries = []
        for entry in run["entries"]:
            if entry["kind"] in ("warning", "stop", "feedback", "error"):
                entries.append(visible_text(entry["text"]))
            elif entry["kind"] != "context":
                self.view.note_gap("provider_projection_unverified")
        if run["status"] == "completed" and not entries:
            self._hooks.pop(handler, None)
        else:
            # Native run.id identifies a configured handler, even across repeated
            # invocations in one turn. This row describes its latest observed state.
            label = visible_text(run.get("statusMessage") or run["eventName"])
            self._hooks[handler] = {
                "id": f"hook/{thread}/{run['id']}",
                "parent_id": thread,
                "kind": "hook",
                "state": run["status"],
                "label": label,
                **({"progress": "\n".join(entries)} if entries else {}),
            }

    def _event(
        self, method: str, params: dict[str, Any], *, archival: bool = False,
        record: CodexNotification | None = None,
    ) -> None:
        if record is not None and method not in ("item/started", "item/completed", "turn/completed") and not (
            method in _ITEM_UPDATES
            and (turn := self._active.get(params.get("turnId"))) is not None
            and turn.thread == params.get("threadId")
            and params.get("itemId") in turn.items
        ):
            self._record_event(record)
        if method == "mcpServer/startupStatus/updated" and params.get("threadId") == self.thread_id:
            if params.get("status") in ("starting", "failed", "cancelled"):
                self.app_connections.pop((params.get("environmentId"), params["name"]), None)
        if not archival and params.get("threadId") == self.thread_id:
            if method == "thread/name/updated":
                self.session_title = params.get("threadName")
            elif method == "thread/closed" or (
                method == "thread/status/changed" and params["status"]["type"] == "notLoaded"
            ):
                self._standing = _codex_standing.Standing()
            elif method == "turn/started":
                self._standing.start_turn(params["turn"]["id"])
            elif params.get("turnId") == self._standing.turn:
                if method == "item/completed":
                    self._standing.completed(params["item"])
            elif method == "turn/completed" and params["turn"]["id"] == self._standing.turn:
                self._standing.start_turn("")
        controls.observe(self, method, params)
        if method == "account/rateLimits/updated":
            quota = params.get("rateLimits")
            if isinstance(quota, dict) and quota.get("limitId") in (None, "codex"):
                reset = (
                    codex_quota_reset(quota)
                    if quota.get("rateLimitReachedType") == "rate_limit_reached"
                    else None
                )
                # Account-wide updates carry no turn id. Freeze the terminal decision at its own native event.
                self.quota_reset = int(reset.timestamp()) if reset is not None else None
            return
        if method == "serverRequest/resolved":
            ident = params["requestId"]
            self._close_request(ident, "unknown")
            if task := self._requests.get(ident):
                task.cancel()
            self.session.answer_closed(display_json(ident))
            return
        if method == "thread/started":
            info = params["thread"]
            if info["id"] == self.thread.id or info["id"] in self.client.children:
                self._threads[info["id"]] = info
            return
        thread = params.get("threadId")
        if thread is None and method in ("warning", "deprecationNotice", "configWarning"):
            thread = self.thread_id
        if not isinstance(thread, str) or (
            thread != self.thread.id and thread not in self.client.children
        ):
            return
        if method in ("warning", "guardianWarning", "deprecationNotice", "configWarning"):
            from ._codex_diagnostics import warning_text

            # Native reports successful automatic reviews through their own lifecycle.
            if method != "guardianWarning" or not params["message"].startswith(
                "Automatic approval review approved ("
            ):
                if message := warning_text(method, params):
                    root = thread == self.thread_id
                    if root:
                        self.warnings.append((method, message))
            return
        if method in ("modelProvider/authRecoveryStarted", "modelProvider/authRecoveryCompleted"):
            return
        if method in ("hook/started", "hook/completed"):
            self._observe_hook(thread, params, completed=method == "hook/completed")
            return
        if method == "thread/status/changed" and thread == self.thread_id:
            for pending in self._waiting.values():
                if pending.needs_receipt_check and params["status"]["type"] != "active":
                    pending.changed.set()
            return
        if method in ("thread/goal/updated", "thread/goal/cleared") and thread == self.thread.id:
            self._goal = params.get("goal")
            self.goal_changed.set()
            self._goals_available = True
            return
        native = params.get("turn")
        if method in ("turn/started", "turn/completed"):
            if not isinstance(native, dict) or not isinstance(native.get("id"), str):
                raise ProtocolDefect("Codex omitted a turn identity")
            turn_id = native["id"]
        else:
            turn_id = params.get("turnId")
            if not isinstance(turn_id, str):
                return
        item = params.get("item")
        if (
            method == "item/started"
            and isinstance(item, dict)
            and item.get("type") == "enteredReviewMode"
        ):
            # Inline review announces the outer identity through its first item.
            turn = self._active.get(turn_id)
            if turn is None:
                turn = self._active[turn_id] = _Turn(
                    turn_id, thread, None if archival else self.qualification_settings()
                )
                self._stop_lineage.start(self, turn.scope, None)
            if turn.thread != thread:
                raise ProtocolDefect("Codex reused a review turn across threads")
            turn.review = True
            if thread == self.thread_id and self.root_id is None:
                self.root_id = turn_id

        if method == "turn/started":
            assert isinstance(native, dict)
            outer = native.get("rootTurnId")
            review = self._active.get(outer) if isinstance(outer, str) else None
            if (
                review is not None
                and review.review
                and review.thread == thread
                and outer != turn_id
            ):
                # Native reports the delegate only here. Its root id explicitly
                # points to the review that owns the items and terminal event.
                review.review_delegate = turn_id
                self._stop_lineage.turns[(thread, turn_id)] = review.scope
                return
            if turn_id in self._active:
                if self._active[turn_id].thread != thread:
                    raise ProtocolDefect("Codex reused an active turn across threads")
                return
            turn = self._active[turn_id] = _Turn(
                turn_id, thread, None if archival else self.qualification_settings()
            )
            self._stop_lineage.start(self, turn.scope, native.get("rootTurnId"))
            for entry in native.get("items", []):
                self._observe_stop_item(thread, turn_id, entry, legacy=self._history_mode(thread) == "legacy")
            if thread == self.thread.id:
                if not archival and isinstance(self._selection, dict):
                    turn.ledger = dict(self._selection)
                self.view.observe_turn(thread, {**_review_turn(native), **turn.ledger})
                self.root_id = turn_id
                if not archival:
                    self.view.observe_run(thread, turn_id, "running")
            return
        item_complete = None
        if method in ("item/started", "item/completed") and isinstance(item, dict):
            self._observe_stop_item(thread, turn_id, item)
            if not archival:
                if method == "item/completed":
                    item_complete = True
                elif item["type"] == "agentMessage":
                    item_complete = False
        turn = self._active.get(turn_id)
        if turn is None or turn.thread != thread:
            if record and method in ("item/started", "item/completed") and isinstance(item, dict):
                row = _row(self.thread_id, thread, turn_id, item, None, state="unknown" if method == "item/started" else "done")
                row["step"]["at"] = _codex_at(params.get("startedAtMs", record.emitted_at_ms))
                self.view.observe(row, retain=True, conversation=self.thread_id, rendered=True,
                                  raw=record.raw or None, item_complete=item_complete)
            elif record and method == "turn/completed":
                self._record_event(record)
            return
        if method == "autoApprovalReview/strictReviewRequired":
            return
        if method in ("item/autoApprovalReview/started", "item/autoApprovalReview/completed"):
            key = "review/" + params["reviewId"]
            state = params["review"]["status"]
            subject = codex_review_subject(params["action"])
            if subject is None:
                self.view.note_gap("provider_projection_unverified")
                subject = "tool action"
            if state == "inProgress":
                turn.progress[key] = "automatic approval review · " + subject
            else:
                turn.progress.pop(key, None)
                if state not in ("approved", "aborted", "denied", "timedOut"):
                    self.view.note_gap("provider_projection_unverified")
            return
        if method == "item/commandExecution/terminalInteraction":
            subject = f"background terminal {params['processId']}"
            if params["stdin"]:
                turn.progress.pop("terminal", None)
            else:
                turn.progress["terminal"] = "waiting for " + subject
            return
        if method == "turn/completed" and isinstance(native, dict):
            unfinished = turn.items.get(turn.final_item, {})
            incomplete = unfinished.get("text", "") if _message(unfinished) == "final" else ""
            outcome = _outcome(
                native, turn.answer or incomplete, streaming=not turn.answer,
                completed_plan=turn.completed_plan,
            )
            terminal: State = "stopped" if native.get("status") == "interrupted" else "failed" if native.get("status") == "failed" else "unknown"
            self._settle_ledger_events((thread, turn_id))
            self._settle_items(turn, terminal, archival=archival)
            if record:
                note = None
                if outcome.reason and not (turn.input_vetoed and outcome.reason == "no_final_answer"):
                    note = str((native.get("error") or {}).get("message") or outcome.reason)
                self._record_event(record, terminal_note=note)
            if not turn.done.done():
                turn.done.set_result(outcome)
            self._active.pop(turn_id)
            self._last_turn[thread] = {
                "id": turn_id,
                "parent_id": thread,
                "kind": "turn",
                "state": native["status"],
                **({"progress": "\n\n".join(turn.progress.values())} if turn.progress else {}),
            }
            if self.root_id == turn_id:
                self.root_id = None
            if thread == self.thread.id:
                self.view.observe_turn(thread, {**_review_turn(native), **turn.ledger})
            if thread == self.thread.id and not archival:
                limited = outcome.reason in ("quota_exhausted", "rate_limited")
                reset = self.quota_reset if outcome.reason == "quota_exhausted" else None
                if limited and (reset is None or reset <= time.time()):
                    reset = codex_message_reset(
                        (native.get("error") or {}).get("message"), datetime.now(UTC)
                    )
                self.view.observe_run(thread, turn_id, outcome.state, limit=outcome.reason if limited else "", reset=reset)
                if outcome.state == "failed" and not turn.input_vetoed:
                    if outcome.reason == "credential_rejected":
                        self.attention = {"kind": "sign_in", "reason": "credential_rejected"}
                    elif outcome.reason == "permission_denied":
                        self.attention = {"kind": "work_failure", "reason": "permission_denied"}
                    elif outcome.reason in ("quota_exhausted", "rate_limited"):
                        self.attention = {"kind": "usage_limit", "reason": outcome.reason}
                        if reset is not None and reset > time.time():
                            self.attention["resets_at"] = reset
                    else:
                        self.attention = {"kind": "work_failure", "reason": "provider_failed"}
                elif outcome.state == "answered":
                    self.attention = None
                    self.quota_reset = None
            if thread == self.thread_id:
                for pending in self._waiting.values():
                    if not pending.queued or (
                        turn.input_vetoed and pending.previous_turn != turn_id
                    ):
                        pending.ended_turns.add(turn_id)
                    if pending.needs_receipt_check:
                        pending.changed.set()
            return
        if method in ("item/started", "item/completed") and isinstance(item, dict):
            item_id = item["id"]
            message = _message(item)
            if method == "item/started":
                turn.items[item_id] = item
                start = params.get("startedAtMs")
                if start is None and record is not None:
                    start = record.emitted_at_ms
                turn.item_observations[item_id] = _ItemObservation(start if type(start) is int else None)
                if message == "final":
                    turn.final_item = item_id
            else:
                if (previous := turn.items.pop(item_id, None)) is not None:
                    self._record_unreplaced_stream(turn, previous, item)
                if thread == self.thread.id and item.get("type") == "userMessage":
                    pending = self._waiting.get(item.get("clientId") or "")
                    if pending:
                        binding = (turn, self._input_binding(item))
                        if _native_digest(item.get("content"), pending.text) != composed_digest(
                            pending.text
                        ) or (pending.observed is not None and pending.observed != binding):
                            raise ProtocolDefect("Codex reported inconsistent input ownership")
                        pending.observed = binding
                        pending.changed.set()
                turn.completed_output(item)
            question = (
                message if isinstance(message, list) and method == "item/completed"
                and not archival and thread == self.thread_id and turn_id == self.root_id
                else None
            )
            row = self._publish(
                turn, item, live=method == "item/started", archival=archival, question=question, record=record,
                item_complete=item_complete,
            )
            if method == "item/completed":
                turn.item_observations.pop(item_id, None)
            if row and question and row.get("messageQuestion"):
                turn.completed_questions[item_id] = row
            if (
                row is not None and method == "item/completed" and not archival
                and thread == self.thread_id and turn_id == self.root_id
            ):
                _codex_mcp_apps.completed(self, row, item)
        elif method.startswith("item/"):
            current = turn.items.get(params.get("itemId") or "")
            if current is not None and (stream := _delta(method, params, current)):
                if stream != "_progress" and record is not None and (observation := turn.item_observations.get(current["id"])) is not None:
                    observation.stream[stream] = record.raw
                self._publish(turn, current, live=True)
            elif current is not None and record and method in _ITEM_UPDATES:
                self._record_event(record)
        elif method == "turn/diff/updated":
            turn.progress["diff"] = params["diff"]
        elif method == "turn/plan/updated":
            lines = [f"{step['status']} · {step['step']}" for step in params["plan"]]
            if isinstance(explanation := params.get("explanation"), str) and explanation:
                lines.insert(0, explanation)
            text = "\n".join(lines)
            turn.progress["plan"] = text
        elif method == "thread/tokenUsage/updated":
            usage = params["tokenUsage"]["last"]
            summary = {"input": usage["inputTokens"], "output": usage["outputTokens"]}
            size = params["tokenUsage"].get("modelContextWindow")
            current = usage.get("totalTokens")
            if type(size) is int and size > 0 and type(current) is int and current >= 0:
                summary["contextPercent"] = round(100 * current / size)
            turn.ledger["usage"] = summary
            if thread == self.thread_id:
                self.view.observe_turn(thread, {"id": turn_id, **turn.ledger})
                self.portable_window = size if type(size) is int and size>0 else None
                self.portable_used = current if type(current) is int and current>=0 else None
            turn.progress["usage"] = (
                f"tokens · {usage['inputTokens']} in · {usage['outputTokens']} out"
            )

    def _observe_stop_item(
        self, thread: str, turn_id: str, item: dict[str, Any], *, legacy: bool = False
    ) -> None:
        scope = self._stop_lineage.turns.get((thread, turn_id))
        if scope is None:
            turn = self._active.get(turn_id)
            if turn is None or turn.thread != thread:
                return
            scope = turn.scope
        self._stop_lineage.item(self, scope, item, legacy=legacy)

    def _publish(
        self,
        turn: _Turn,
        item: dict[str, Any],
        *,
        live: bool,
        archival: bool = False,
        question: list[dict] | None = None,
        state: State = "done",
        record: CodexNotification | None = None,
        item_complete: bool | None = None,
    ) -> dict[str, Any]:
        from ._reply_figures import ReplyMarkdown

        row = _row(self.thread_id, turn.thread, turn.id, item, None, streaming=live, state=state)
        if state != "done":
            row["source"]["displayOnly"] = True
        if isinstance(row, ReplyMarkdown) and row.files:
            row.completed_here = not live and not archival and turn.thread == self.thread_id
        step = row["step"]
        observation = turn.item_observations.get(item["id"])
        if observation is not None:
            started = observation.started_at
            step["at"] = _codex_at(started, observation.observed_at)
            if observation.raw_selector:
                step["raw"] = observation.raw_selector
            completed = record.params.get("completedAtMs") if record else None
            if "took" not in step and not live:
                if started is not None and type(completed) is int and completed >= started:
                    step["took"] = {"millis": completed - started, "source": "provider"}
                else:
                    step["took"] = {
                        "millis": (time.monotonic_ns() - observation.observed_ns) // 1_000_000,
                        "source": "observed",
                    }
        elif record:
            step["at"] = _codex_at(record.params.get("completedAtMs", record.emitted_at_ms))
        row = in_conversation(row, self.thread_id)
        self.view.observe(
            row,
            retain=live or _native_tail(item),
            rendered=not live and item["type"] != "userMessage",
            question=question,
            history_origin="live" if record and live else None,
            archival=archival,
            raw=record.raw if record and record.raw else None,
            item_complete=item_complete,
        )
        if observation is not None:
            observation.raw_selector = row["step"].get("raw")
        return row

    def _settle_items(self, turn: _Turn, state: State, *, archival: bool = False) -> None:
        for item in turn.items.values():
            self._record_unreplaced_stream(turn, item, None, state=state)
            self._publish(turn, item, live=False, state=state, archival=archival)

    def _record_unreplaced_stream(
        self,
        turn: _Turn,
        previous: dict,
        completed: dict | None,
        *,
        state: State = "done",
    ) -> None:
        observation = turn.item_observations.get(previous["id"])
        if observation is None:
            return
        for part, raw in observation.stream.items():
            if completed is None and part not in ("content", "_output"):
                continue
            original = previous.get(part)
            reported = completed.get(part) if completed is not None else None
            if not original or original == reported:
                continue
            if isinstance(original, str) and isinstance(reported, str) and original in reported:
                continue
            label, verb = {
                "text": ("streamed text", "sys"),
                "aggregatedOutput": ("streamed command output", "run"),
                "_output": ("streamed patch output", "edit"),
                "changes": ("streamed proposed patch", "edit"),
                "summary": ("streamed reasoning summary", "think"),
                "content": ("streamed reasoning detail", "think"),
            }[part]
            text = (
                "\n".join(str(entry.get("diff", "")) for entry in original)
                if part == "changes"
                else "\n".join(original)
                if isinstance(original, list)
                else str(original)
            )
            self._ledger_row(
                turn.thread,
                turn.id,
                "stream",
                f"{previous['id']}/stream/{part}",
                text,
                {
                    "verb": verb,
                    "object": label,
                    "state": state,
                    "actor": {"kind": "agent" if turn.thread == self.thread_id else "child"},
                },
                raw,
            )

    def _goal_key(self) -> list[Any]:
        return [self._goal["createdAt"], self._goal["objective"]] if self._goal else ["", ""]

    async def rewind_prompt(self, turn: str, item: str) -> tuple[str, set[str]]:
        state = controls._state(self)
        if state is None:
            raise UnsupportedCapability("Codex has not loaded this thread")
        async with state.lock, self.view.lock:
            source = await self._turn_info(self.thread.id, turn, full=True)
            first_user = next(
                (row.get("id") for row in (source or {}).get("items", ()) if row.get("type") == "userMessage"),
                None,
            )
            if first_user != item:
                raise UnsupportedCapability("The selected prompt is no longer the start of this turn")
            return await controls._rewind(self, state, {"beforeTurnId": turn}, grant="message.edit")

    async def stop_goal_turn(self, root: str, goal: list[Any]) -> str:
        return await self.act("work.stop", root, {}, expected_goal=goal)

    async def clear_selected_goal(self, action: str, goal: list[Any]) -> str:
        ids: list[int] = []
        await self.goal("clear", {}, on_result_id=ids.append, expected_goal=goal)
        return f"codex-rpc/{ids[0]}"

    async def goal_clear_receipt(self, action: str, goal: list[Any]) -> str | None:
        # Codex's correlated clear reply has no durable client action id.
        return None

    async def inspect_goal(self, target: str) -> tuple[str, str]:
        if target != self.thread.id or not self._goals_available:
            raise UnsupportedCapability("Codex goals are unavailable")
        self.require_permits("goal.inspect")
        ids: list[int] = []
        reply = await self.goal("get", {}, on_result_id=ids.append)
        native = f"codex-rpc/{ids[0]}"
        goal = reply["goal"]
        if goal is None:
            return native, "no goal is set"
        if goal.get("status") not in GOAL_STATUSES or not isinstance(goal.get("objective"), str):
            raise ProtocolDefect("Codex returned an unreadable goal status")
        return native, f"{goal['status']} · {goal['objective']}"

    async def change_composer_goal_status(self, target: str, status: str) -> tuple[str, str]:
        native, report = await self.inspect_goal(target)
        if self._goal is None:
            return native, report
        ids: list[int] = []
        await self.goal("set", {"status": status}, on_result_id=ids.append, expected_goal=self._goal_key())
        return f"codex-rpc/{ids[0]}", ""

    async def replace_composer_goal(
        self, target: str, objective: str, previous_cleared: Callable[[str], None]
    ) -> str:
        # A new composer objective starts its own goal. Editing in the goal form
        # keeps the old goal's budget and accumulated usage.
        if target != self.thread.id or not self._goals_available:
            raise UnsupportedCapability("Codex goals are unavailable")
        if not objective.strip() or len(objective) > 4_000:
            raise InvalidAgentRequest("Codex goal objectives allow 1–4000 characters")
        self.require_permits("goal.set")
        await self.goal("get", {})
        ids: list[int] = []
        original = ""
        if self._goal is not None:
            await self.goal("clear", {}, on_result_id=ids.append, expected_goal=self._goal_key())
            original = f"codex-rpc/{ids[-1]}"
            previous_cleared(original)
        try:
            reply = await self.goal(
                "set", {"objective": objective, "status": "active"},
                expected_goal=["", ""], on_result_id=ids.append,
            )
        except (UnsupportedCapability, InvalidAgentRequest) as error:
            if original:
                raise IncompleteNativeAction(
                    original, partial=True, reason="previous_goal_cleared_new_goal_refused"
                ) from error
            raise
        if not isinstance(goal := reply.get("goal"), dict) or (
            goal.get("objective") != objective or goal.get("status") != "active"
        ):
            raise ProtocolDefect("Codex did not confirm the new active objective")
        return original or f"codex-rpc/{ids[-1]}"

    async def goal(
        self,
        verb: str,
        arguments: Mapping[str, Any],
        *,
        on_result_id: Callable[[int], None] | None = None,
        expected_goal: list[Any] | None = None,
    ) -> dict[str, Any]:
        if verb not in ("get", "set", "clear"):
            raise InvalidAgentRequest("invalid goal operation")
        allowed = {"objective", "status", "tokenBudget"} if verb == "set" else set()
        if set(arguments) - allowed or verb == "set" and not arguments:
            raise InvalidAgentRequest("invalid goal arguments")
        if "objective" in arguments and (
            not isinstance(arguments["objective"], str) or not arguments["objective"].strip()
        ):
            raise InvalidAgentRequest("a goal needs an objective")
        if "status" in arguments and arguments["status"] not in GOAL_STATUSES:
            raise InvalidAgentRequest("invalid goal status")
        if (
            "tokenBudget" in arguments
            and arguments["tokenBudget"] is not None
            and (
                type(arguments["tokenBudget"]) is not int
                or not 0 < arguments["tokenBudget"] <= 2**63 - 1
            )
        ):
            raise InvalidAgentRequest("invalid goal budget")
        if verb == "set" and "objective" not in arguments and self._goal is None:
            raise InvalidAgentRequest("a new goal needs an objective")
        def check_write() -> None:
            self.require_permits("goal." + verb)
            if expected_goal is not None and self._goal_key() != expected_goal:
                raise UnsupportedCapability("the selected goal changed", reason="goal_changed")

        had_goal = self._goal is not None
        reply = await self.client.request(
            "thread/goal/" + verb,
            {
                "threadId": self.thread.id,
                **arguments,
                **({"origin": "automatic"} if verb != "get" else {}),
            },
            on_result_id=on_result_id,
            on_write=check_write if verb != "get" else None,
        )
        if not isinstance(reply, dict):
            raise ProtocolDefect("Codex returned an invalid goal")
        if verb == "clear":
            if not isinstance(reply.get("cleared"), bool):
                raise ProtocolDefect("Codex did not acknowledge clearing the goal")
            self._goal = None
            if expected_goal is not None and not had_goal and reply["cleared"]:
                raise ProtocolDefect("Codex cleared a goal after reporting that none was set")
            if had_goal and not reply["cleared"]:
                raise UnsupportedCapability("the Codex goal was already cleared", reason="goal_changed")
        else:
            goal = reply["goal"]
            if goal is not None and (
                not isinstance(goal, dict) or goal.get("threadId") != self.thread.id
            ):
                raise ProtocolDefect("Codex returned a goal for a different thread")
            self._goal = goal
            if verb == "set" and (
                not isinstance(goal, dict)
                or any(
                    goal.get(key) != (value.strip() if key == "objective" else value)
                    for key, value in arguments.items()
                )
            ):
                raise ProtocolDefect("Codex acknowledged different goal settings")
        self.goal_changed.set()
        self._goals_available = True
        return reply

    def recap_focus(self, viewer: str, sequence: int, focus: str) -> str:
        return controls.recap_focus(self, viewer, sequence, focus)

    def work(self) -> list[dict[str, Any]]:
        rows = [
            {
                "id": self.thread.id,
                "kind": "conversation",
                "state": "working" if self.root_id else "idle",
            }
        ]
        for child, parent in self.client.children.items():
            info = self._threads.get(child, {})
            native = info.get("status", {})
            rows.append(
                {
                    "id": child,
                    "parent_id": parent,
                    "kind": "child",
                    "state": info.get("activity")
                    or (native.get("type", "unknown") if isinstance(native, dict) else "unknown"),
                    "label": info.get("agentNickname") or info.get("agentRole") or "subagent",
                }
            )
        rows.extend(self._last_turn.values())
        rows.extend(
            {
                "id": t.id,
                "parent_id": t.thread,
                "kind": "turn",
                "state": "working",
                **({"progress": "\n\n".join(t.progress.values())} if t.progress else {}),
            }
            for t in self._active.values()
        )
        if self._goal:
            rows.append(
                {
                    "id": "goal/" + self.thread.id,
                    "parent_id": self.thread.id,
                    "kind": "goal",
                    "state": self._goal["status"],
                    "label": self._goal["objective"]
                    + (
                        f" · {self._goal['tokensUsed']}/{self._goal['tokenBudget']} tokens"
                        if self._goal.get("tokenBudget") is not None
                        else f" · {self._goal.get('tokensUsed', 0)} tokens"
                    ),
                }
            )
        return [*rows, *self._hooks.values(), *controls.work(self)]

    def delegation_modes(self) -> dict[str, str] | None:
        from . import _codex_worker_controls as controls
        state = controls._state(self)
        permission = controls._current_permission(self)
        if state and permission and not state.interaction_unconfirmed:
            return {"permission": permission, "interaction": controls._current_mode(self, state)}
        return None

    def available_actions(self) -> list[dict[str, Any]]:
        if not self.connected or self.client.draining:
            return []
        actions: list[dict[str, Any]] = [
            {"operation": "work.stop", "target": turn.id} for turn in self._active.values()
        ]
        if self._native_controls is not None and not self.busy() and (cwd := self.review_workspace):
            actions.append(_project_init.offer(self.thread_id, cwd))
        if self._goals_available:
            actions.append({"operation": "goal.inspect", "label": "Read goal status", "target": self.thread.id, "forms": [{"fields": []}]})
            actions.append(
                {
                    "operation": "goal.set",
                    "target": self.thread.id,
                    "forms": goal_form(bool(self._goal)),
                }
            )
            goal = self._goal
            actions.append({
                "operation": "goal.clear", "target": "goal/" + self.thread.id,
                "_goal": self._goal_key(),
                "_goal_active": bool(goal and goal.get("status") == "active"),
            })
        return [*actions, *controls.available(self)]

    async def act(
        self,
        operation: str,
        target_id: str,
        args: dict[str, Any],
        on_native_reply: Callable[[str], None] | None = None,
        *, expected_goal: list[Any] | None = None,
    ) -> str:
        if not any(
            entry["operation"] == operation and entry["target"] == target_id
            for entry in self.available_actions()
        ):
            raise UnsupportedCapability("Codex action is unavailable for this target")
        ids = []
        if operation == "work.stop":
            if args:
                raise InvalidAgentRequest("stopping a turn takes no arguments")
            turn = self._active[target_id]
            def check_stop() -> None:
                self.require_permits(operation)
                if expected_goal is not None:
                    self.require_permits("goal.clear")
                    if (
                        self.root_id != target_id or self._goal_key() != expected_goal
                        or not self._goal or self._goal.get("status") != "active"
                    ):
                        raise UnsupportedCapability("the active goal turn changed")

            refusal = None
            try:
                await self.client.request(
                    "turn/interrupt",
                    {"threadId": turn.thread, "turnId": turn.review_delegate or target_id},
                    on_result_id=ids.append,
                    on_write=check_stop,
                )
            except CodexAppServerResponseError as error:
                if on_native_reply and error.request_id is not None:
                    on_native_reply(f"codex-rpc/{error.request_id}")
                if error.code != -32600:
                    raise
                refusal = error
            else:
                if on_native_reply:
                    on_native_reply(f"codex-rpc/{ids[0]}")

            try:
                if turn.done.done():
                    state = turn.done.result().state
                else:
                    native = None if turn.review else await self._turn_info(turn.thread, target_id)
                    state = "inProgress" if turn.review else native.get("status") if native else None
                    if state == "inProgress":
                        async with asyncio.timeout(8):
                            if not refusal and not turn.done.done():
                                await _codex_stop.contain(self, turn.scope, final=False)
                            state = (await asyncio.shield(turn.done)).state
            except TimeoutError:
                if not refusal:
                    self._stop_lineage.later(self, turn.scope, completion=turn.done)
                raise
            if state in ("answered", "completed", "failed") or (refusal and state == "interrupted"):
                raise AgentRuntimeError(
                    "The selected turn ended before it could be stopped",
                    code="turn_ended_before_stop",
                )
            if refusal:
                raise refusal
            if state != "interrupted":
                raise ProtocolDefect("Codex did not confirm the interruption")
            await _codex_stop.contain(self, turn.scope)
        elif operation in ("goal.set", "goal.clear"):
            await self.goal(operation.removeprefix("goal."), args, on_result_id=ids.append)
        else:
            return await controls.apply(self, operation, target_id, args, on_native_reply)
        return f"codex-rpc/{ids[0]}"

    async def _answer(
        self, request: CodexServerRequest, changes: object, *, allow_standing: bool = True,
    ) -> None:
        params = request.params
        thread_id = str(params["threadId"])
        if thread_id != self.thread.id and thread_id not in self.client.children:
            try:
                await self._child_info(thread_id)
            except SessionMismatch:
                self.client.complete_callback(request.request_id)
                return
        if request.request_id not in self._ledger_requests:
            self._record_request(request)
        work_id = str(params.get("turnId") or params["threadId"])
        request_id = display_json(request.request_id)
        family = _answer_family(request)
        scope = "root" if thread_id == self.thread.id else "child"
        if not params.get("turnId"):
            scope += "-thread"
        operation = f"request.answer.{family}.{scope}" if family else ""

        if request.method == "mcpServer/elicitation/request" and params.get("serverName") == WORKFLOW_SERVER:
            # Skid's own tools have two named, single-use decisions on the root turn.
            # An internal request can never acquire an external tool server's authority.
            operation = ""
            meta = params.get("_meta")
            if family == "mcp-permission" and scope == "root" and isinstance(meta, dict):
                if meta.get("tool_name") == HANDOFF:
                    operation = "request.answer.worktree-handoff.root"
                elif meta.get("tool_name") in ("unlink_pull_request", "unlink_pull_requests"):
                    operation = "request.answer.pull-request-unlink.root"
        turn_id = params.get("turnId")
        turn = self._active.get(str(turn_id)) if turn_id else None
        if turn_id:
            source_profile = turn.source_profile if turn and turn.thread == thread_id else None
        else:
            source_profile = self.qualification_settings()
        selected_grant = ""
        standing = self._standing
        boundary = None
        selection: _codex_standing.Selection | None = None
        repeat = False

        def source_available() -> bool:
            return source_profile is not None and source_profile == self.qualification_settings()

        def authorize() -> None:
            nonlocal selection
            self.require_permits(operation)
            if not source_available():
                raise UnsupportedCapability("Codex work settings changed before the decision")
            if selected_grant:
                self.require_permits(selected_grant)
            if boundary and selected_grant == operation + ".standing":
                if (
                    standing is not self._standing or thread_id != self.thread.id
                    or standing.scope(
                        family, params, request.request_id, self.effective, changes
                    ) != boundary
                    or (repeat and not standing.covers(boundary))
                ):
                    raise UnsupportedCapability("Codex approval scope changed")
                if not repeat:
                    selection = standing.select(params, boundary, changes)

        async def choice(title: str, decisions: dict[str, Any]) -> Any:
            nonlocal selected_grant, repeat, boundary
            grants = {
                label: f"{operation}.{effect}"
                for label, value in decisions.items()
                if (effect := policy_effect(value))
            }
            if (
                allow_standing and scope == "root" and family in ("command", "file")
                and "allow once" in decisions
            ):
                boundary = standing.scope(
                    family, params, request.request_id, self.effective, changes
                )
                if boundary and self.permits(operation + ".standing"):
                    if source_available() and standing.covers(boundary):
                        selected_grant = operation + ".standing"
                        repeat = True
                        return "accept"
                    title += "\n" + ("folders" if family == "file" else "sandbox working directory")
                    title += "\n" + boundary.boundary
                    if family == "command":
                        title += "\nsandbox policy\n" + _show_operation(self.effective["sandbox"])
                        title += "\nfile and network permissions\n" + boundary.permission
                    decisions[boundary.label] = "accept"
                    grants[boundary.label] = operation + ".standing"
                elif family == "command":
                    access, _ = _codex_standing.command_access(self.effective, params)
                    if access == "require_escalated":
                        title += "\nthis command requests execution outside the sandbox."
                    elif access == "use_default":
                        title += "\nthis command requests the default sandbox."
                    else:
                        title += "\nsandbox confinement is unverified for this command."
            labels = [
                label for label in decisions if label not in grants or self.permits(grants[label])
            ]
            unavailable = [label for label in decisions if label not in labels]
            instructions = " · ".join(labels)
            if unavailable:
                instructions += "\nunverified on this profile · " + " · ".join(unavailable)
            selected, _ = await self.session.ask(
                "approval",
                title,
                instructions,
                labels.__contains__,
                operation=operation if labels else "",
                source_available=source_available,
                work_id=work_id,
                request_id=request_id,
                choices=labels,
            )
            selected_grant = grants.get(selected, "")
            return decisions[selected]

        match request.method:
            case "item/tool/requestUserInput":
                answers: dict[str, dict[str, list[str]]] = {}
                questions = params.get("questions")
                if not isinstance(questions, list):
                    raise ProtocolDefect("Codex sent an invalid question")
                for question in questions:
                    options = question.get("options") or []
                    labels = [item["label"] for item in options]
                    other = bool(labels) and question.get("isOther") is True
                    choices = [*labels, "None of the above"] if other else labels
                    free_text = not labels or other
                    text = question["question"]
                    if labels:
                        text += "\n" + "\n".join(
                            f"{option['label']} · {option['description']}" for option in options
                        )
                        if other:
                            text += "\nNone of the above · optional note"
                    instructions = "type an answer." if free_text else "choose an answer."
                    if params.get("isBlocking") is False:
                        instructions += " automatic timeout unverified. answer or skip manually."
                    answer, note = await self.session.ask(
                        "question",
                        text,
                        instructions,
                        lambda value, free_text=free_text, choices=choices: (
                            bool(value.strip()) and (free_text or value in choices)
                        ),
                        operation=operation,
                        source_available=source_available,
                        work_id=work_id,
                        request_id=request_id,
                        choices=choices,
                        allows_text=free_text,
                        file_source=(thread_id, str(turn_id)) if free_text and turn_id else None,
                        allows_note=bool(options),
                        allows_skip=True,
                    )
                    if not answer and not note:
                        native_answers = []
                    elif answer in choices:
                        native_answers = [answer]
                        if note.strip():
                            native_answers.append(f"user_note: {note.strip()}")
                    else:
                        # Native free text is a note, with a synthetic selection for mixed questions.
                        native_answers = ["None of the above"] if labels else []
                        native_answers.append(f"user_note: {answer.strip()}")
                    answers[question["id"]] = {"answers": native_answers}
                response: dict[str, Any] = {"answers": answers}
            case "item/permissions/requestApproval":
                permissions = params.get("permissions")
                decision = await choice(
                    f"codex requested permissions\n{_show_operation(params)}",
                    {
                        "allow this turn": "turn",
                        "allow this turn with strict automatic review": "strict",
                        "allow this session": "session",
                        "deny": None,
                    },
                )
                response = {
                    "permissions": permissions if decision else {},
                    "scope": "session" if decision == "session" else "turn",
                    **({"strictAutoReview": True} if decision == "strict" else {}),
                }
            case "mcpServer/elicitation/request":
                schema = params.get("requestedSchema")
                form = (
                    elicitation_form(schema)
                    if family == "mcp-form" and isinstance(schema, dict)
                    else None
                )
                if family == "mcp-unfillable" or family == "mcp-form" and form is None:
                    # Closing an unanswered request does not save a refusal on the tool server.
                    await self.client.respond(
                        request.request_id, {"action": "cancel", "content": None}
                    )
                    self._close_request(request.request_id, "stopped")
                    reason = (
                        "requires an external page" if params.get("mode") == "url"
                        else "requires a field this client cannot enter"
                    )
                    self._show_output(f"{params['serverName']} {reason}. request canceled.", work_id)
                    return
                if not family:
                    await self.session.ask(
                        "approval",
                        str(
                            params.get("message") or params.get("title") or "provider verification"
                        ),
                        "this request needs its provider verification flow.",
                        lambda _: False,
                        operation="",
                        work_id=work_id,
                        request_id=request_id,
                    )
                    return
                message = _show_operation(params)
                if (
                    family == "mcp-permission"
                    and params.get("serverName") == WORKFLOW_SERVER
                    and isinstance(meta := params.get("_meta"), dict)
                    and meta.get("tool_name") == HANDOFF
                    and isinstance(args := meta.get("tool_params"), dict)
                    and isinstance(prompt := args.get("continuationPrompt"), str)
                    and len(prompt.encode()) > 32 * 1024
                ):
                    # Native permission metadata also repeats the tool arguments in display text.
                    # Show the exact selection and full prompt once in the ordinary approval.
                    message = _show_operation({"serverName": WORKFLOW_SERVER, "_meta": {"tool_name": HANDOFF, "tool_params": args}})
                server = str(params["serverName"])
                meta = params.get("_meta")
                tool = meta.get("tool_name") if isinstance(meta, dict) else None
                source = f"{server} · {tool}" if isinstance(tool, str) and tool else server
                if form is not None:
                    if source == server and turn and turn.thread == thread_id:
                        # A standalone server request has no calling-item id on this protocol.
                        active = [
                            item["tool"] for item in turn.items.values()
                            if item.get("type") == "mcpToolCall" and item.get("server") == server
                            and isinstance(item.get("tool"), str)
                        ]
                        if len(active) == 1:
                            source += f" · running tool: {active[0]}"
                    answer, _ = await self.session.ask(
                        "question",
                        str(params.get("message") or "provide the requested information"),
                        f"send answers to {server}, decline to provide them, or cancel the request.",
                        lambda value: form.response(value) is not None,
                        operation=operation,
                        source_available=source_available,
                        work_id=work_id,
                        request_id=request_id,
                        choices=["decline", "cancel"],
                        allows_text=True,
                        form={"label": source, "fields": form.fields},
                    )
                    submitted = form.response(answer)
                    if submitted is None:
                        raise ProtocolDefect("Recorded Codex reply does not match its form")
                    response = submitted
                else:
                    response = await choice(f"tool approval · {source}\n{message}", mcp_choices(family, params))
            case "item/fileChange/requestApproval":
                decisions = {
                    "allow once": "accept",
                    "deny and continue": "decline",
                    "cancel turn": "cancel",
                }
                if changes is None:
                    result = await self.client.request(
                        "thread/items/read",
                        {
                            "threadId": params["threadId"],
                            "turnId": params["turnId"],
                            "itemIds": [params["itemId"]],
                        },
                    )
                    if isinstance(result, dict):
                        for entry in result["data"]:
                            item = entry["item"]
                            if (
                                entry["turnId"] == params["turnId"]
                                and item.get("id") == params["itemId"]
                                and item.get("type") == "fileChange"
                            ):
                                changes = item.get("changes")
                                break
                if changes is None:
                    decisions = {"cancel turn": "cancel"}
                    self.view.note_gap("provider_projection_unverified")
                heading = f"codex requested file changes\n{_show_operation(params, changes=changes)}"
                if isinstance(changes, list) and changes and isinstance(changes[0], dict):
                    heading = file_approval_heading("file change", changes[0].get("path"), heading, len(changes))
                decision = await choice(heading, decisions)
                response = {"decision": decision}
            case "item/commandExecution/requestApproval":
                decision = await choice(
                    command_approval_heading(
                        params.get("command"), f"codex requested command access\n{_show_operation(params)}"
                    ),
                    {
                        label: decision for label, decision in command_choices(params).items()
                        if family != "command" or decision != "acceptForSession"
                    },
                )
                response = {"decision": decision}
            case "execCommandApproval" | "applyPatchApproval":
                decision = await choice(
                    f"codex requested approval\n{_show_operation(params)}",
                    {
                        "allow once": "approved",
                        "allow this session": "approved_for_session",
                        "deny": "denied",
                        "cancel turn": "abort",
                    },
                )
                response = {"decision": decision}
            case _:
                raise ProtocolDefect("Codex sent an unsupported interactive operation")
        try:
            await self.client.respond(request.request_id, response, on_write=authorize)
        except UnsupportedCapability:
            if repeat:
                # An automatic answer lost its scope before the actual write.
                # No human answer was recorded. Leave the native request actionable.
                await self._answer(request, changes, allow_standing=False)
                return
            # The write guard rejected this response before contacting the provider.
            # Keep its native request visible until Codex withdraws it.
            await self.session.ask(
                "question"
                if family in ("question", "question-default", "mcp-form")
                else "approval",
                "provider settings changed. the answer is recorded locally and has not been sent.",
                "waiting for the provider to close this request.",
                lambda _: False,
                operation="",
                work_id=work_id,
                request_id=request_id,
            )
            return
        if selection is not None:
            selection.written = True
            standing.retain(selection)
        self.session.answer_submitted(request_id)
        decision = response.get("decision") or response.get("action")
        if "permissions" in response:
            decision = "accept" if response["permissions"] else "decline"
        allowed = decision in ("accept", "acceptForSession", "approved", "approved_for_session") or isinstance(decision, dict)
        denied = decision in ("decline", "denied", "reject", "cancel", "abort")
        if (row := self._close_request(request.request_id, "declined" if denied else "done")) is not None:
            step = row["step"]
            self._ledger_row(
                thread_id, str(turn_id or ""), "decision", row["id"].removeprefix("ledger/") + "/decision",
                str(step["object"]), {
                    "verb": "allow" if allowed else "deny" if denied else "answer",
                    "object": step["object"], "state": "declined" if denied else "done",
                    "actor": {"kind": "harness"} if repeat else {"kind": "author", "name": "caller"},
                    "at": _codex_at(None),
                },
            )


def _answer_family(request: CodexServerRequest) -> str:
    params = request.params
    match request.method:
        case "item/tool/requestUserInput":
            family = "question-default" if params.get("isBlocking") is False else "question"
        case "item/commandExecution/requestApproval":
            kind = params.get("kind", "command")
            if kind == "writeStdin":
                family = "stdin"
            elif kind != "command":
                # The humanCommand checkpoint requires native proof of a human decision.
                return ""
            elif params.get("networkApprovalContext") is not None:
                family = "network"
            elif params.get("additionalPermissions") is not None:
                family = "command-permissions"
            else:
                family = "command"
        case "item/fileChange/requestApproval":
            family = "file"
        case "item/permissions/requestApproval":
            family = "permissions"
        case "mcpServer/elicitation/request":
            family = mcp_family(params)
        case _:
            return ""
    return family


def _show_operation(params: dict[str, object], **details: object) -> str:
    rows: list[str] = []

    def add(name: str, value: object, indent: str) -> None:
        label = indent + visible_text(name).replace("\n", "\\n")
        match value:
            case dict() | list():
                if not value:
                    rows.append(label + (" empty object" if isinstance(value, dict) else " empty list"))
                    return
                rows.append(label)
                children = value.items() if isinstance(value, dict) else enumerate(value, 1)
                for key, child in children:
                    add(str(key), child, indent + "  ")
            case _:
                text = value if isinstance(value, str) else display_json(value)
                first, *rest = visible_text(text).split("\n")
                rows.append(label + " " + (first if text else '""'))
                rows.extend(indent + "  " + line for line in rest)

    for name, value in (params | details).items():
        if name not in ("threadId", "turnId", "itemId", "approvalId", "environmentId", "startedAtMs") and value is not None:
            add(name, value, "")
    return "\n".join(rows)


def _native_input(prompt: Input, *, inline_images: bool = False) -> list[dict[str, str]]:
    if isinstance(prompt, str):
        return [{"type": "text", "text": prompt}]
    parts = [{"type": "text", "text": prompt.text}] if prompt.text else []
    for attachment in prompt.attachments:
        if inline_images:
            # The native queue can transcode localImage when it takes custody.
            data = attachment.path.read_bytes()
            if sha256(data).hexdigest() != attachment.sha256:
                raise InvalidAgentRequest("staged attachment digest changed")
            encoded = base64.b64encode(data).decode("ascii")
            parts.append({"type": "image", "url": f"data:{attachment.media_type};base64,{encoded}"})
        else:
            parts.append({"type": "localImage", "path": str(attachment.path)})
    return parts


def _native_digest(content: object, expected: Input | None) -> str | None:
    # Direct input retains the sealed path. The native queue retains inline bytes.
    files = (
        {str(a.path): a for a in expected.attachments}
        if isinstance(expected, ComposedInput)
        else {}
    )

    def attachment(part: dict[str, Any]) -> tuple[str, str, str] | None:
        if part.get("type") == "localImage" and isinstance(path := part.get("path"), str):
            if a := files.get(path):
                return a.kind, a.media_type, a.sha256
        if files and part.get("type") == "image" and isinstance(url := part.get("url"), str):
            prefix, separator, data = url.partition(",")
            if separator and prefix.startswith("data:") and prefix.endswith(";base64"):
                mime = prefix.removeprefix("data:").removesuffix(";base64")
                if mime in IMAGE_TYPES:
                    return base64_part_digest("image", mime, data)
        return None

    return native_digest(content, attachment)


def _outcome(
    turn: Mapping[str, Any], answer: str, *, streaming: bool = False, completed_plan: str = ""
) -> Outcome:
    answer = visible_text(assistant_markdown(answer, streaming=streaming))
    status = turn.get("status")
    if status == "completed":
        return Outcome("answered", answer=answer if answer.strip() else visible_text(completed_plan))
    if status == "interrupted":
        return Outcome("interrupted", answer=answer)
    if status == "failed":
        error = turn.get("error") or {}
        info = error.get("codexErrorInfo")
        reason = (
            {
                "contextWindowExceeded": "capacity_refused",
                "usageLimitExceeded": "quota_exhausted",
                "rateLimitExceeded": "rate_limited",
                "unauthorized": "credential_rejected",
            }.get(info, "provider_failed")
            if isinstance(info, str)
            else "provider_failed"
        )
        if isinstance(info, dict) and len(info) == 1:
            kind, detail = next(iter(info.items()))
            if kind in (
                "httpConnectionFailed",
                "responseStreamConnectionFailed",
                "responseStreamDisconnected",
                "responseTooManyFailedAttempts",
            ) and isinstance(detail, dict):
                status_code = detail.get("httpStatusCode")
                if type(status_code) is int:
                    reason = {401: "credential_rejected", 403: "permission_denied", 429: "rate_limited"}.get(
                        status_code, reason
                    )
        return Outcome("failed", reason, answer)
    raise ProtocolDefect("Codex completed a turn with an unrecognized disposition")


_ITEM_UPDATES = {
    "item/fileChange/patchUpdated", "item/fileChange/outputDelta", "item/agentMessage/delta",
    "item/plan/delta", "item/commandExecution/outputDelta", "item/reasoning/summaryTextDelta",
    "item/reasoning/summaryPartAdded", "item/reasoning/textDelta",
}


def _delta(method: str, params: Mapping[str, Any], item: dict[str, Any]) -> str:
    if method == "item/fileChange/patchUpdated":
        item["changes"] = params["changes"]
        return "changes"
    elif method in (
        "item/agentMessage/delta",
        "item/plan/delta",
        "item/commandExecution/outputDelta",
    ):
        key = "aggregatedOutput" if item["type"] == "commandExecution" else "text"
        item[key] = (item.get(key) or "") + params["delta"]
        return key
    elif method in (
        "item/reasoning/summaryTextDelta",
        "item/reasoning/summaryPartAdded",
        "item/reasoning/textDelta",
    ):
        content = method == "item/reasoning/textDelta"
        field = "content" if content else "summary"
        parts = item.get(field) or []
        index = params["contentIndex" if content else "summaryIndex"]
        if not 0 <= index <= len(parts):
            return ""
        if index == len(parts):
            parts.append("")
        parts[index] += params.get("delta", "")
        item[field] = parts
        return field
    elif method == "item/mcpToolCall/progress":
        item["_progress"] = params["message"]
        return "_progress"
    elif method == "item/fileChange/outputDelta":
        item["_output"] = item.get("_output", "") + params["delta"]
        return "_output"
    return ""


def _native_tail(item: Mapping[str, Any]) -> bool:
    # These native outputs may lose details at permanent history's preview boundary.
    return item["type"] in (
        "commandExecution",
        "fileChange",
        "mcpToolCall",
        "dynamicToolCall",
    ) and bool(
        item.get("aggregatedOutput")
        or item.get("changes")
        or item.get("result")
        or item.get("contentItems")
        or item.get("_progress")
        or item.get("_output")
    )


def _message(item: dict[str, Any]) -> Literal["final", "prose"] | list[dict]:
    """Classify the pinned native message identically for notifications and replay."""
    if item.get("type") != "agentMessage":
        return "prose"
    if item.get("delivery") != "async":
        return "final" if item.get("phase") == "final_answer" else "prose"
    questions = item.get("questions")
    if not isinstance(questions, list) or not questions:
        return "prose"
    fields = []
    for ordinal, question in enumerate(questions):
        if (
            not isinstance(question, dict)
            or not isinstance(title := question.get("title"), str)
            or not title.strip()
        ):
            return "prose"
        choices = question.get("options")
        if choices is not None and not (
            isinstance(choices, list) and all(isinstance(c, str) and c.strip() for c in choices)
        ):
            return "prose"
        fields.append({
            "ordinal": ordinal,
            "question": title,
            **({"choices": choices} if choices else {}),
            "allowsAttachments": True,
        })
    return fields


def _row(
    conversation: str,
    thread: str,
    turn: str,
    item: dict[str, Any],
    cutoff: str | None,
    *,
    streaming: bool = False,
    state: State = "done",
) -> dict[str, Any]:
    kind = item["type"]
    if (
        kind == "mcpToolCall"
        and item.get("server") == WORKFLOW_SERVER
        and item.get("tool") == _sent_message.NAME
    ):
        if item.get("status") == "completed" and not item.get("error"):
            ident = item["id"]
            # A legacy item-N is a position, sealed only with the whole snapshot.
            end = cutoff if _positional_id(ident) else ident
            row = _sent_message.published_block("codex", thread, turn, ident, end, item.get("result"))
            if row is not None:
                row["workId"] = turn if thread == conversation else thread
                row["role"] = "reply"
                row["step"] = {"id": ident, "state": state, "actor": {"kind": "agent"}}
                return row
    text = _visible(item, streaming=streaming)
    row = block("codex", thread, turn, item["id"], kind, cutoff, text)
    row["role"] = {"userMessage": "prompt", "agentMessage": "reply"}.get(kind, "step")
    step = codex_step(item, row["visibleText"], state="running" if streaming else state)
    row["step"] = step
    if kind != "userMessage":
        actor = "harness" if step.get("verb") == "sys" else "agent" if thread == conversation else "child"
        step["actor"] = {"kind": actor}
    if kind == "hookPrompt" or step.get("verb") == "other":
        row["source"]["displayOnly"] = True
    if (
        item["type"] == "userMessage" and thread == conversation
        and isinstance(action := item.get("clientId"), str) and _valid_uuid(action)
    ):
        row["authoredAction"] = action
    if item["type"] == "agentMessage" and not streaming:
        from . import _reply_figures
        from ._shell_blocks import commands

        row = _reply_figures.assistant(row, item["text"], visible_markdown=text)
        if lines := commands(item["text"]):
            row["shellLines"] = lines

    if item["type"] == "plan" and not streaming and text.strip():
        row = ProposedPlan(row, text)
    if (
        item["type"] == "mcpToolCall" and item.get("server") == WORKFLOW_SERVER
        and item.get("tool") == "html_render"
    ):
        from ._published_html import PublishedCall, returned_attachment

        result = item.get("result")
        if (
            item.get("status") == "completed" and item.get("error") is None
            and isinstance(result, dict) and not result.get("isError")
        ):
            content = result.get("structuredContent")
            if attachment := returned_attachment(content if content is not None else result.get("content")):
                row = PublishedCall(row, item["id"], attachment)
    elif item.get("status") in {"completed", "failed"} and (cutoff or not _positional_id(item["id"])):
        result = item.get("result")
        media = []
        if item["type"] == "mcpToolCall" and isinstance(result, dict) and not item.get("error"):
            media = _tool_images.images(result.get("content"), result.get("structuredContent"))
        elif item["type"] == "dynamicToolCall":
            media = _tool_images.images(item.get("contentItems"), dynamic=True)
        if media:
            row = _tool_images.ToolImages(row, media)
    row["workId"] = turn if thread == conversation else thread
    if item["type"] == "fileChange" and item.get("status") == "completed":
        paths = []
        for change in item["changes"]:
            kind = change.get("kind") or {}
            if kind.get("type") not in ("add", "update"):
                continue
            path = kind.get("move_path") or change.get("path")
            if isinstance(path, str) and path not in paths:
                paths.append(path)
        if paths:
            row["editFiles"] = paths
        if files := codex_code_files(item, row["visibleText"]):
            row["codeFiles"] = files
    return row


def _visible(item: dict[str, Any], *, streaming: bool = False) -> str:
    kind = item["type"]
    if kind == "userMessage":
        return tool_content(item["content"])
    if kind == "agentMessage":
        text = assistant_markdown(item["text"], streaming=streaming)
        if not text and isinstance(fields := _message(item), list):
            return "\n\n".join(field["question"] for field in fields)
        return text
    if kind == "plan":
        return item["text"]
    if kind == "reasoning":
        return "\n".join(item.get("summary") or ())
    if kind == "hookPrompt":
        return "\n".join(fragment["text"] for fragment in item["fragments"])
    if kind == "functionCallOutput":
        return delegated_output(item)
    if kind == "collabAgentToolCall":
        lines = [item["tool"] + " · " + item["status"]]
        if item.get("prompt"):
            lines.append(item["prompt"])
        for child in item["receiverThreadIds"]:
            state = (item.get("agentsStates") or {}).get(child, {})
            if label := " · ".join(filter(None, (state.get("status"), state.get("message")))):
                lines.append(label)
        return "\n".join(lines)
    if kind == "subAgentActivity":
        return f"{item['agentPath']} · {item['kind']}"
    if kind in ("enteredReviewMode", "exitedReviewMode"):
        return f"review {'started' if kind == 'enteredReviewMode' else 'ended'} · {item['review']}"
    if kind == "contextCompaction":
        return "conversation compacted"
    if kind == "imageView":
        return f"image · {item['path']}"
    if kind == "imageGeneration":
        return "\n".join(
            str(part)
            for part in (
                f"image · {item['status']}",
                item.get("revisedPrompt"),
                item.get("savedPath"),
                display_json(item["failure"]) if item.get("failure") else "",
            )
            if part
        )
    if kind == "sleep":
        return f"wait · {item['durationMs']} ms"
    if kind == "commandExecution":
        command = item.get("command", "")
        output = item.get("aggregatedOutput") or ""
        if item.get("status") == "declined":
            status = (
                "Terminal interaction · Declined"
                if item.get("source") == "unifiedExecInteraction"
                else "Declined"
            )
            return "\n".join(filter(None, (f"$ {command}", status, output)))
        lines = [command, output]
        if item.get("exitCode") is not None:
            lines.append(f"exit {item['exitCode']}")
        return "\n".join(filter(None, lines))
    if kind == "fileChange":
        return codex_file_change(item, streaming=streaming)
    if kind == "mcpToolCall":
        lines = [f"{item['server']}.{item['tool']}", display_json(item["arguments"])]
        if result := item.get("result"):
            lines.append(tool_content(result.get("content")))
            if result.get("structuredContent") is not None:
                lines.append(display_json(_tool_images.without_image_data(result["structuredContent"])))
        if progress := item.get("_progress"):
            lines.append(progress)
        if error := item.get("error"):
            lines.append(f"error · {error['message']}")
        return "\n".join(line for line in lines if line)
    if kind == "dynamicToolCall":
        return "\n".join(
            line
            for line in (
                item["tool"],
                display_json(item["arguments"]),
                tool_content(item.get("contentItems")),
            )
            if line
        )
    if kind == "webSearch":
        lines = [f"web search · {item['query']}"]
        for result in item.get("results") or []:
            if isinstance(result, dict):
                lines.extend(str(result[k]) for k in ("title", "url") if result.get(k))
        return "\n".join(lines)
    return f"[unrecognized public item · {kind}]"


def _positional_id(ident: str) -> bool:
    return ident.startswith("item-") and ident[5:].isdecimal()


def _legacy_passage_items(turn: dict[str, Any]) -> list[tuple[dict[str, Any], str | None]]:
    items = turn.get("items")
    if turn.get("itemsView") != "full" or not isinstance(items, list):
        raise ProtocolDefect("Codex returned an incomplete full-history turn")
    # Only an explicit native turn start supplies these fields. Older implicit
    # turns get a replay position in place of a durable turn identity.
    explicit = bool(turn.get("rootTurnId")) or type(turn.get("startedAt")) is int
    cutoff = turn["id"] if explicit and turn["status"] == "completed" else None
    # A native item-N is a position. Sealing the complete ordered public
    # snapshot prevents a replacement at that position from inheriting a quote.
    snapshot = "legacy-turn:" + sha256(display_json(items).encode()).hexdigest() if cutoff else None
    return [
        (
            item,
            snapshot if _positional_id(item["id"]) else cutoff,
        )
        for item in items
    ]


def _review_turn(native: dict) -> dict:
    record = {"id": native["id"]}
    states = {"inProgress": "running", "completed": "done", "interrupted": "stopped", "failed": "failed"}
    status = native.get("status")
    if isinstance(status, str) and status in states:
        record["state"] = states[status]
    for source, name in (("startedAt", "startedAt"), ("completedAt", "endedAt")):
        if stamp := review_timestamp(native.get(source)):
            record[name] = stamp
    if type(ms := native.get("durationMs")) is int and ms >= 0:
        record["took"] = {"millis": ms, "source": "provider"}
    return record


def _codex_at(value: object, observed: datetime | None = None) -> dict[str, str]:
    if stamp := review_timestamp(value, milliseconds=True):
        return {"value": stamp, "source": "provider"}
    return {"value": (observed or datetime.now(UTC)).isoformat(), "source": "observed"}


async def _page(
    client: CodexAppServerClient,
    conversation: str,
    thread: str,
    cursor: str,
    direction: str,
    history_mode: str,
    history: AppHistory | None = None,
) -> dict[str, Any]:
    turn_cursor, turn, cutoff, next_turn, item_cursor = (
        json.loads(cursor) if cursor else ("", "", "", "", "")
    )
    native_items: list[tuple[dict[str, Any], str | None]] | None = None
    after = ""
    turns = []
    if not turn:
        try:
            page = await client.request(
                "thread/turns/list",
                {
                    "threadId": thread,
                    "itemsView": "full" if history_mode == "legacy" else "notLoaded",
                    "sortDirection": direction,
                    "limit": 1,
                    "cursor": turn_cursor or None,
                },
            )
        except CodexAppServerResponseError as error:
            if not cursor and error.is_unmaterialized_history(thread):
                return {"blocks": [], "next_cursor": ""}
            raise
        if not isinstance(page, dict):
            raise ProtocolDefect("Codex returned an invalid turn page")
        if not page["data"]:
            return {"blocks": [], "next_cursor": ""}
        current = page["data"][0]
        turn = current["id"]
        if thread == conversation:
            turns.append(_review_turn(current))
        cutoff = turn if current["status"] == "completed" else ""
        next_turn = page.get("nextCursor") or ""
        if history_mode == "legacy":
            native_items = _legacy_passage_items(current)
            if direction == "desc":
                native_items.reverse()
    if native_items is None:
        items = await client.request(
            "thread/items/list",
            {
                "threadId": thread,
                "turnId": turn,
                "sortDirection": direction,
                "limit": 1,
                "cursor": item_cursor or None,
            },
        )
        if not isinstance(items, dict):
            raise ProtocolDefect("Codex returned an invalid item page")
        native_items = []
        for entry in items["data"]:
            if entry["turnId"] != turn:
                raise ProtocolDefect("Codex returned an item from a different turn")
            native_items.append((entry["item"], cutoff))
        after = items.get("nextCursor") or ""
    rows = []
    for item, sealed in native_items:
        if row := _row(conversation, thread, turn, item, sealed, streaming=not cutoff):
            if history and thread == conversation == history.native and isinstance(fields := _message(item), list):
                positional = history_mode == "legacy" and _positional_id(item["id"])
                if not positional or sealed:
                    history.display_question(row, fields, positional=positional)
            rows.append(row)
    if after:
        following = json.dumps(["", turn, cutoff, next_turn, after], separators=(",", ":"))
    elif next_turn:
        following = json.dumps([next_turn, "", "", "", ""], separators=(",", ":"))
    else:
        following = ""
    return {"blocks": rows, "next_cursor": following, "turns": turns}
