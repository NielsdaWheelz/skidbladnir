"""The managed worker's Claude SDK conversation and native prompt acknowledgements."""

from __future__ import annotations

import asyncio
import hashlib
import json
import logging
import os
import re
import subprocess
import warnings
from collections import Counter, OrderedDict
from collections.abc import AsyncIterator, Awaitable, Callable, Mapping
from contextlib import AsyncExitStack, asynccontextmanager
from dataclasses import dataclass, field
from datetime import datetime
from math import ceil
from pathlib import Path
from threading import Event
from time import time
from types import ModuleType
from typing import Any, Literal
from uuid import uuid4

from . import (
    _claude_background,
    _claude_controls,
    _claude_daemon,
    _claude_mcp_apps,
    _project_init,
    _reply_figures,
    claude_control,
)
from ._action_forms import WORKFLOW_LOCATIONS
from ._app_history import AppHistory
from ._claude_commands import command_actions, run_command
from ._claude_diagnostics import SESSION_DIAGNOSTICS
from ._claude_guidance import ClaudeApprovalGuidance
from ._claude_history import (
    command_block,
    compaction_block,
    content_blocks,
    saved_workspace,
    tool_call_ids,
    tool_figure,
    tool_outputs,
    workflow_member_id,
)
from ._claude_project_init import ProjectInit
from ._claude_resume_dialog import ClaudeResumeDialogs
from ._claude_stream import ClaudeStream
from ._claude_work import ClaudeWork, control_work, work_stop_grant, workflow_start_offer
from ._input_attachments import (
    CLAUDE_TYPES,
    ComposedInput,
    Input,
    claude_input_digest,
    claude_steer_id,
    composed_digest,
    require_input,
)
from ._input_history import InputBindings, TimedInput
from ._limits import _MAX_FINAL_TEXT_BYTES
from ._review_items import block as review_block
from ._review_items import (
    command_approval_heading,
    file_approval_heading,
    tool_content,
    visible_text,
)
from ._review_steps import Actor, State, activity, typed_row
from ._review_view import WINDOW_BYTES
from ._selection import Selection, selection
from ._session_interaction import SessionInteraction
from ._worker_qualification import (
    CLAUDE_ENDPOINT_KEY,
    CLAUDE_ENROLLED_ENDPOINT,
    claude_requires_inference_route,
    enrolled_claude_inference_route,
)
from ._workflow_output import CLAUDE_SENT_MESSAGE, CLAUDE_TOOLS, WorkflowOutput
from ._workflow_output import SERVER as WORKFLOW_SERVER
from .claude_sdk import ClaudePermissionRequests, ClaudeSdkAdapter, session_client
from .errors import (
    IncompleteNativeAction,
    InvalidAgentRequest,
    LaunchRefused,
    ProtocolDefect,
    SdkUnavailable,
    SessionMismatch,
    UnsupportedCapability,
)
from .worker import LAUNCH_ENVIRONMENT, Attention, Outcome

_STEER_CUSTODY_SECONDS = 90.0
# Suppress native model traffic before the worker owns input.
_STARTUP_ENV = {
    "CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY": "0",
    "CLAUDE_CODE_RESUME_INTERRUPTED_TURN": "0",
}
_SDK_CHECKPOINTS = "CLAUDE_CODE_ENABLE_SDK_FILE_CHECKPOINTING"
_NO_CHECKPOINTS = "CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING"
_CHECKPOINT_REWINDS = ("rewind_files", "rewind_both")
_INIT_JOURNAL_ERRORS = (OSError, SessionMismatch, json.JSONDecodeError, UnicodeDecodeError)


@dataclass(frozen=True)
class _UnboundMessage:
    model_id: str | None
    rows: list[dict[str, Any]]
    raw: bytes | None


@dataclass
class _RequestRow:
    row: dict[str, Any]
    kind: str
    decision_actor: Actor
    choice: str = ""


def _private_assistant(message: dict[str, Any]) -> bool:
    local = message.get("local_command_run")
    return isinstance(local, dict) and local.get("command") == "heapdump"


@dataclass
class _Root:
    result: asyncio.Future[Outcome]
    admitted: Callable[[str, str], None]
    id: str
    partial: str = ""
    steered: set[str] = field(default_factory=set)
    bound: bool = False
    origin: dict[str, Any] | None = None
    observed: bool = False
    input_digest: str | None = None
    init: ProjectInit | None = None


@dataclass
class _Steer:
    action: str
    changed: asyncio.Event = field(default_factory=asyncio.Event)
    refused: bool = False
    result: dict[str, Any] | None = None


class ClaudeWorker:
    async def unread_revision(self) -> str:
        return ""

    @property
    def can_steer(self) -> bool:
        return self.session.interaction is None

    blocking_question = False
    attachment_provider = "Claude"
    attachment_types = CLAUDE_TYPES

    @staticmethod
    def validate_input(prompt: ComposedInput, _operation: str) -> None:
        _claude_controls.validate_input(prompt)

    def __init__(
        self, sdk: ModuleType, client: Any, session: SessionInteraction, thread: str, cwd: Path,
        flag_environment: dict[str, str],
    ) -> None:
        self.history = ClaudeSdkAdapter.session_history(thread, cwd)
        self.thread_id = thread
        self.cwd = cwd
        self.workspace_confirmed = True
        self.fresh_conversation = False
        self.session_home = False
        self.restart_empty = False
        self.on_workspace: Callable[[Path], None] | None = None
        self.on_input: Callable[[str], None] | None = None
        self.model = ""
        self.model_provider: str | None = None
        self.orchestration: bool | None = None
        self.interrupt_receipts = False
        self.checkpoints_wanted = False
        self.queue_permission_policy = ""
        self.sdk = sdk
        self.client = client
        self.session = session
        if session.bind_native_view:
            session.bind_native_view(thread)
        session.review_view.question_owner = (session.question_files, "claude", thread)
        self.sent_calls: set[str] = set()
        self.figure_calls: dict[tuple[str, str], tuple[str, dict[str, Any]]] = {}
        self.mcp_app_capabilities: set[str] = set()
        self.mcp_app_calls: dict[str, tuple[str, str, dict]] = {}
        self.root: _Root | None = None
        self.context_request: tuple[str, str, int] | None = None
        self._root_observer: asyncio.Task[None] | None = None
        self.pending: dict[str, _Root] = {}
        self.completed: OrderedDict[str, Outcome] = OrderedDict()
        self.prompt_suggestion: tuple[str, str] | None = None
        self.tasks = ClaudeWork()
        self.cut_children: dict[str, str] | None = None
        self.claude_controls = _claude_controls.ControlState(rewind_enabled=True)
        self._inventory_read: asyncio.Task[dict[str, Any]] | None = None
        self._inventory_snapshot: tuple[int, float, Selection] | None = None
        self.commands: dict[str, dict[str, Any]] = {}
        self.catalog_ready = False
        self.terminal_commands: set[str] = set()
        self.native_command_names: set[str] = set()
        self.native_skills: set[str] = set()
        self.workflows_enabled = False
        self.enrolled_inference_route = False
        self._flag_environment = flag_environment
        self.goal: dict[str, Any] | None = None
        self.deferred_goal: tuple[str, set[str]] | None = None
        self.failed_goal_turn: str | None = None
        self.workflow_receipts: dict[str, dict[str, str]] = {}
        self.queued_payloads: dict[str, str] = {}
        self.native_queue: set[str] = set()
        self.changed = asyncio.Event()
        self.streams: dict[tuple[str, str], ClaudeStream] = {}
        self.displaced_streams: dict[tuple[str, str], ClaudeStream] = {}
        self.request_rows: dict[str, _RequestRow] = {}
        self.hook_rows: dict[tuple[str, str], dict[str, Any]] = {}
        self.portable_window: int | None = None
        self.portable_used: int | None = None
        self.last_assistant: dict[str, str] = {}
        self.result_index: int | None = None
        self.steering: _Steer | None = None
        self.unowned: set[str] = set()
        self.synthetic = False
        self.connected = True
        self.attention: Attention | None = None
        self.rejected_limits: dict[str, int | None] = {}
        self.limit_root = ""
        self.permits: Callable[[str], bool] = lambda _: False
        self.check_input_owner: Callable[[str, str | None], None] = lambda _action, _operation: None

    @staticmethod
    async def check_account(executable: Path, cwd: Path) -> None:
        environment = {
            key: value for key, value in os.environ.items() if key not in LAUNCH_ENVIRONMENT
        }
        try:
            result = await asyncio.to_thread(
                subprocess.run,
                [str(executable), "auth", "status", "--json"],
                cwd=cwd,
                env=environment,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.DEVNULL,
                timeout=8,
            )
            status = json.loads(result.stdout)
        except (OSError, subprocess.TimeoutExpired, ValueError):
            raise LaunchRefused("provider_unavailable") from None
        if isinstance(status, dict):
            if result.returncode == 0 and status.get("loggedIn") is True:
                # auth status identifies the selected helper without running it.
                # SDK initialization would run it before live grants are checked.
                if status.get("apiKeySource") == "apiKeyHelper":
                    raise LaunchRefused("credential_route_unverified")
                return
            if result.returncode == 1 and status.get("loggedIn") is False:
                raise LaunchRefused("credential_unavailable")
        raise LaunchRefused("provider_unavailable")

    @classmethod
    @asynccontextmanager
    async def open(
        cls,
        executable: Path,
        cwd: Path,
        session: SessionInteraction,
        model: str | None,
        effort: str | None,
        permission: str | None,
        resume: str = "",
        *,
        stopping: asyncio.Event,
        checkpoint_restore: bool = False,
        empty_session_id: str = "",
        resume_dialogs: ClaudeResumeDialogs | None = None,
        prompt_suggestions: bool = False,
        output: WorkflowOutput | None = None,
        additional_dirs: tuple[Path, ...] = (),
        qualification: Callable[[Mapping[str, object] | None], frozenset[str]] | None = None,
        saved_modes: Mapping[str, str] | None = None,
        new_thread_permission: str | None = None,
        on_workspace: Callable[[Path], None] | None = None,
        session_home: bool = False,
        fork_from: str = "",
        fork_cwd: Path | None = None,
        move_from: Path | None = None,
    ) -> AsyncIterator[ClaudeWorker]:
        import claude_agent_sdk as sdk

        if resume and session.review_view.cut_pending:
            # The journal bookmark has no control request ID. A resumed process
            # could do work before the worker can reconcile its view.
            raise SessionMismatch("The pending Claude rewind has no exact control acknowledgement")
        guidance = ClaudeApprovalGuidance(
            lambda ident: session.answer_submitted(ident),
            lambda text, work: worker._show_output(text, work),
        )

        def closed(ident: str) -> None:
            guidance.decision_closed(ident)
            session.answer_closed(ident)
            worker._settle_request_row(ident, "")

        def submitted(ident: str, behavior: str) -> None:
            guidance.decision_submitted(ident)
            worker._settle_request_row(ident, behavior)

        checkout = cwd if fork_from or move_from is not None else None
        if move_from is not None:
            cwd = move_from
        if fork_from:
            if resume or fork_cwd is None:
                raise LaunchRefused("retained_selection_changed")
            # The local SDK materializes the selected ancestry before its first
            # user turn. Only its newly allocated child acquires a native writer.
            source_history = ClaudeSdkAdapter.session_history(fork_from, fork_cwd)
            resume = await asyncio.to_thread(
                _claude_controls.fork_saved, sdk, source_history, session.question_files
            )
            cwd = fork_cwd
        if empty_session_id:
            if resume or fork_from:
                raise SessionMismatch("An unsaved session cannot also be resumed or forked")
            # Claude allocates empty conversation ids client-side. If the old writer
            # flushed a journal during close, use the ordinary saved resume path.
            history = ClaudeSdkAdapter.session_history(empty_session_id, cwd)
            if await asyncio.to_thread(history.locate, empty_session_id, str(cwd)):
                resume = empty_session_id
        thread = resume or empty_session_id or str(uuid4())
        from ._claude_permissions import session_choices

        permissions = ClaudePermissionRequests(thread, submitted, closed)

        # SDK permissions fire for asks. A profile's allowed rules or explicit
        # bypass still govern its normal tools.
        async def _permission(
            name: str,
            command: dict[str, Any],
            context: Any,
        ) -> Any:
            # Checked mcp_call asks use this reserved native ID. They have no
            # conversation turn to own a prompt, so the app gets a refusal.
            if re.fullmatch(r"toolu_mcp_call_[0-9a-f]{32}", context.tool_use_id or ""):
                return sdk.PermissionResultDeny(message="This app tool requires interactive approval")
            work_id = ""
            request_id = permissions.for_tool(context.tool_use_id)
            if child := context.agent_id:
                # The SDK dispatches controls concurrently with its ordinary message stream.
                # Wait only for system frames already received before this exact request.
                while worker.connected and permissions.awaiting_work(request_id):
                    await worker.changed.wait()
                if not worker.connected:
                    raise asyncio.CancelledError
                work_id = worker.tasks.agent_owners.get(child, "")
                if not work_id or worker.tasks.child_for_work(work_id) != child:
                    session.review_view.note_gap("provider_projection_unverified")
                    return sdk.PermissionResultDeny(
                        message="Claude did not identify the work that requested permission"
                    )
            scope = "child" if work_id else "root"
            if name == "ExitPlanMode":
                # The native tool's proposed plan is displayed in the conversation.
                # Implementation requires a separate user input, as in T3's adapter.
                if ask := permissions.tools.get(request_id):
                    call = worker.figure_calls.get((work_id or "main", context.tool_use_id))
                    turn = call[1]["source"]["turn"] if call else ""
                    worker._open_request_row(request_id, turn, work_id, "approval",
                                             "continue from the proposed plan", ask.raw, interactive=False)
                return sdk.PermissionResultDeny(
                    message=(
                        "The client captured your proposed plan. Stop here and wait for the "
                        "user's feedback or implementation request in a later turn."
                    )
                )
            turn = work_id or (await worker.tool_root(context.tool_use_id) if context.tool_use_id else "")
            if name == "AskUserQuestion":
                operation = f"request.answer.question.{scope}"
                ask = permissions.tools.get(request_id)
                if ask:
                    worker._open_request_row(request_id, turn or "", work_id, "question",
                                             "answer a question", ask.raw)
                result = await _ask(
                    session,
                    command,
                    turn or "",
                    request_id,
                    operation,
                    (worker.thread_id, turn) if turn else None,
                )
                permissions.prepare_answer(request_id, lambda: worker.permits(operation))
                return sdk.PermissionResultAllow(updated_input=result)
            details = json.dumps(command, ensure_ascii=False, indent=2)
            if name == "Workflow" and isinstance(script := command.get("script"), str):
                inputs = {k: v for k, v in command.items() if k != "script"}
                details = (
                    json.dumps(inputs, ensure_ascii=False, indent=2) + "\n\n" if inputs else ""
                ) + script
            heading = context.title or f"claude requested {name}"
            if name == "Bash":
                heading = command_approval_heading(command.get("command"), heading)
            elif name in ("Write", "Edit", "Read", "MultiEdit"):
                heading = file_approval_heading(name.lower(), command.get("file_path"), heading)
            elif name == "NotebookEdit":
                heading = file_approval_heading("edit notebook", command.get("notebook_path"), heading)
            operation = ""
            if name and request_id and context.tool_use_id:
                family = "bash" if name == "Bash" else "tool"
                operation = f"request.answer.{family}.{scope}"
            root = worker.root
            init = root.init if root is not None else None
            init_tool = bool(
                init is not None
                and not child
                and request_id
                and context.tool_use_id
                and name in ("Write", "Edit")
                and init.selects(command.get("file_path"))
            )
            if init_tool:
                operation = _project_init.OPERATION

            def current_init_request() -> bool:
                # Steering changes attribution, while the same native ask stays pending.
                return (
                    init is not None
                    and root is not None
                    and worker.root is root
                    and worker.review_workspace == str(init.path.parent)
                )

            note_operation = operation + ".note" if name == "Bash" else ""
            session_operation = operation + ".session"
            session_rules = {}
            ask = permissions.tools.get(request_id)
            if ask and ask.may_add_rules and not init_tool and worker.permits(session_operation):
                session_rules = await session_choices(
                    name, context.suggestions, ask.may_offer_whole_tool,
                    worker.client._query._send_control_request,
                )
            choices = ("allow once", *session_rules, "deny", "cancel turn")
            if init_tool:
                choices = ("allow once", "deny")
            if ask:
                worker._open_request_row(request_id, root.id if root else "", work_id, "approval", heading, ask.raw)
            answer, note = await session.ask(
                "approval",
                "\n".join(
                    filter(
                        None,
                        [
                            heading,
                            context.description,
                            context.decision_reason,
                            details,
                        ],
                    )
                ),
                " · ".join(choices),
                lambda value: value in choices,
                operation=operation,
                source_available=current_init_request if init_tool else None,
                work_id=turn or "",
                request_id=request_id,
                choices=choices,
                allows_note=(lambda: worker.permits(note_operation))
                if note_operation and request_id and context.tool_use_id
                else False,
            )

            def enabled() -> bool:
                return (
                    worker.permits(operation)
                    and (
                        answer not in session_rules
                        or permissions.tools.get(request_id) is ask and worker.permits(session_operation)
                    )
                    and (not init_tool or current_init_request())
                    and (not note or worker.permits(note_operation))
                )

            permissions.prepare_answer(request_id, enabled)
            if decision := worker.request_rows.get(request_id):
                decision.choice = answer
            if init is not None and init_tool and answer == "deny" and enabled():
                init.denied = True
            if answer in ("deny", "cancel turn"):
                canceled = answer == "cancel turn"
                reason = "turn canceled by the owner" if canceled else "permission denied by the owner"
                return sdk.PermissionResultDeny(message=note or reason, interrupt=canceled)
            if note:
                guidance.prepare(request_id, context.tool_use_id, work_id, note, enabled)
            return sdk.PermissionResultAllow(
                updated_input=command, updated_permissions=session_rules.get(answer)
            )
        saved_cwd: str | None = None

        if resume:
            saved = await asyncio.to_thread(sdk.get_session_info, resume, str(cwd))
            history = ClaudeSdkAdapter.session_history(resume, cwd)
            journal = await asyncio.to_thread(history.locate, resume, str(cwd))
            if saved is None or saved.session_id != resume or journal is None:
                raise SessionMismatch(
                    "The requested Claude conversation is unavailable in this folder"
                )
            # A native resume may re-enter its saved checkout before the first
            # public SDK event, even when launched from the trusted main project.
            from ._claude_trust import workspace_trusted
            saved_cwd = await asyncio.to_thread(saved_workspace, journal, resume, saved.cwd)
            if not saved_cwd or not await asyncio.to_thread(
                workspace_trusted, Path(saved_cwd), session_home=session_home
            ):
                raise LaunchRefused("workspace_trust_required")
            if Path(saved_cwd).resolve(strict=True) != cwd:
                await cls.check_account(executable, Path(saved_cwd))

        async def observe_output(data: Any, _id: Any, _ctx: Any) -> dict[str, Any]:
            if output is not None:
                if data.get("hook_event_name") == "PreToolUse":
                    output.observe_claude(data, worker.thread_id, worker.tool_root)
                else:
                    output.finish_claude(data)
            return {}

        hooks = {
            event: [sdk.HookMatcher(matcher="Bash", hooks=[guidance.hook])]
            for event in ("PostToolUse", "PostToolUseFailure")
        }
        if output is not None:
            matchers = [sdk.HookMatcher(matcher=tool, hooks=[observe_output]) for tool in CLAUDE_TOOLS]
            hooks["PreToolUse"] = matchers
            for event in ("PostToolUse", "PostToolUseFailure"):
                hooks[event].extend(matchers)
        saved_modes = saved_modes or {}
        permission = _claude_controls.saved_permission(saved_modes, permission)
        allow_auto, allow_full = _claude_controls.cached_permission_limits()
        # Start restrictive while revalidating a previously selected elevated mode.
        launch_permission = permission
        if (
            permission == "bypassPermissions"
            and (saved_modes or not allow_full)
            or (permission == "auto" and (saved_modes or not allow_auto))
        ):
            launch_permission = "default"
        if new_thread_permission:
            # Read this account and project's native settings before selecting
            # a mode. No ordinary input is admitted during the handshake.
            launch_permission = "default"
        flag_environment = _STARTUP_ENV.copy()
        settings: dict[str, Any] = {"env": flag_environment}
        # The SDK overlays its child's process environment. Leave Claude's own
        # environment and profile settings alone when the birth has no override.
        environment = {**dict.fromkeys(LAUNCH_ENVIRONMENT, ""), _SDK_CHECKPOINTS: "false"}
        if window := os.environ.get("SKID_MANAGED_AUTO_COMPACT_WINDOW"):
            if not re.fullmatch(r"[0-9]{6,7}", window) or not 100_000 <= int(window) <= 1_000_000:
                raise LaunchRefused("invalid_auto_compact_window")
            settings["autoCompactWindow"] = int(window)
            flag_environment["CLAUDE_CODE_AUTO_COMPACT_WINDOW"] = window
            environment["CLAUDE_CODE_AUTO_COMPACT_WINDOW"] = window
        options = sdk.ClaudeAgentOptions(
            session_id=None if resume else thread,
            resume=resume or None,
            cli_path=executable,
            cwd=cwd,
            add_dirs=list(additional_dirs),
            model=model,
            effort=effort,
            permission_mode=launch_permission,
            system_prompt={
                "type": "preset",
                "preset": "claude_code",
                **({"append": (
                    "Use send_to_user for Markdown the user must read in full before this turn ends, "
                    "such as a draft before a question. Do not repeat it in your final reply."
                )} if output else {}),
            },
            setting_sources=["user", "project", "local"],
            settings=json.dumps(settings),
            env=environment,
            can_use_tool=_permission,
            mcp_servers={WORKFLOW_SERVER: output.server()} if output else {},
            allowed_tools=[*CLAUDE_TOOLS, CLAUDE_SENT_MESSAGE] if output else [],
            hooks=hooks,
            extra_args={
                # This makes an explicit later selection possible. Native keeps
                # the initial permission mode and enforces project and admin limits.
                **({"allow-dangerously-skip-permissions": None} if allow_full else {}),
                "replay-user-messages": None,
                "forward-subagent-text": None,
                "include-hook-events": None,
            },
            include_partial_messages=True,
            max_buffer_size=_MAX_FINAL_TEXT_BYTES + 64 * 1024,
        )
        # SDK-internal diagnostics can contain native output. The worker owns
        # the content-free failure message and the terminal owns visible output.
        sdk_logger = logging.getLogger(sdk.__name__)
        sdk_logger.addHandler(logging.NullHandler())
        sdk_logger.propagate = False
        client = session_client(
            options, cwd if session_home else None, permissions=permissions, guidance=guidance,
            resume_dialogs=resume_dialogs, prompt_suggestions=prompt_suggestions,
        )
        worker = cls(sdk, client, session, thread, cwd, flag_environment)
        if resume_dialogs is not None:
            resume_dialogs.bind_ledger(
                thread,
                lambda request, raw, interactive: worker._open_request_row(
                    request, "", "", "question", "compact before continuing", raw, interactive,
                ),
                worker._settle_request_row,
            )
        worker.claude_controls.full_at_launch = allow_full
        worker.fresh_conversation = not (resume or fork_from)
        worker.session_home = session_home
        worker.on_workspace = on_workspace
        try:
            with warnings.catch_warnings():
                # The selected profile intentionally supplies the bypass if configured.
                warnings.simplefilter("ignore", sdk.CanUseToolShadowedWarning)
                async with AsyncExitStack() as resume_gate:
                    if resume:
                        profile = Path(
                            os.environ.get("CLAUDE_CONFIG_DIR", str(Path.home() / ".claude"))
                        )
                        try:
                            await resume_gate.enter_async_context(
                                _claude_daemon.wait_for_profile(
                                    profile, stopping, checkpoint=checkpoint_restore
                                )
                            )
                        except _claude_daemon.ProfileBusy:
                            raise LaunchRefused("native_writer_busy") from None
                        except UnsupportedCapability:
                            raise LaunchRefused("native_writer_unverified") from None
                        await _claude_background.check_resume(executable, cwd, resume)
                        if stopping.is_set():
                            raise LaunchRefused("launch_cancelled")
                    await client.connect()
        except sdk.ClaudeSDKError:
            raise SdkUnavailable("Claude worker could not start its native session") from None
        try:
            native_settings = await worker._load_settings(pin_endpoint=True)
            await worker._model_choices()
            await worker.claude_controls.sign_ins.discover(worker)
            await _claude_controls.apply_permission_limits(worker)
            if new_thread_permission:
                state = worker.claude_controls
                available = _claude_controls._mode_choices(worker)
                if state.permission_limits is None or not state.mode:
                    raise LaunchRefused("new_thread_permission_unavailable")
                requested_mode = _claude_controls._PERMISSION_MODES[new_thread_permission]
                mode = _claude_controls.initial_mode(
                    new_thread_permission, permission, native_settings, available
                )
                if mode != requested_mode:
                    state.permission_notice = f"settings limit the new-thread choice {new_thread_permission}"
                if state.mode != mode:
                    if not qualification or "mode.set" not in qualification(
                        worker.qualification_settings()
                    ):
                        raise LaunchRefused("new_thread_permission_unavailable")
                    _, effect = await _claude_controls._request(worker, "set_permission_mode", mode=mode)
                    if effect.get("mode") != mode:
                        raise LaunchRefused("new_thread_permission_unavailable")
                    state.mode = mode
            if saved_modes:
                state = worker.claude_controls
                if saved_modes.get("unconfirmed_permission"):
                    state.permission_notice = "the previous permission change was not confirmed"
                state.interaction_unconfirmed = bool(saved_modes.get("unconfirmed_interaction"))
                available = _claude_controls._mode_choices(worker)
                selected = saved_modes.get("permission")
                if not selected and permission in ("bypassPermissions", "auto"):
                    selected = "Full access" if permission == "bypassPermissions" else "Auto"
                if selected and (
                    not qualification
                    or "mode.set" not in qualification(worker.qualification_settings())
                ):
                    raise LaunchRefused("saved_permission_unavailable")
                if selected and selected not in available:
                    if selected not in ("Full access", "Auto") or "Supervised" not in available:
                        raise LaunchRefused("saved_permission_unavailable")
                    state.permission_notice = f"settings limit the saved choice {selected}"
                    selected = (
                        "Auto"
                        if selected == "Full access" and "Auto" in available
                        else "Supervised"
                    )
                    if permission != "plan":
                        permission = available[selected]
                if saved_modes.get("interaction") == "plan":
                    state.before_plan = available.get(selected or "") or saved_modes.get("prior")
                if permission and state.mode != permission:
                    if (
                        permission not in (*available.values(), "plan", "dontAsk")
                        or not qualification
                        or ("settings.mode" if permission == "plan" else "mode.set")
                        not in qualification(worker.qualification_settings())
                    ):
                        raise LaunchRefused("saved_permission_unavailable")
                    _, effect = await _claude_controls._request(
                        worker, "set_permission_mode", mode=permission
                    )
                    if effect.get("mode") != permission:
                        raise LaunchRefused("saved_permission_unavailable")
                    state.mode = permission
                await _claude_controls.apply_permission_limits(worker)
            if additional_dirs:
                _, directory_rules = await _claude_controls._request(
                    worker, "list_permission_rules"
                )
                reported = {
                    row.get("path")
                    for row in directory_rules.get("state", {}).get("workspaceDirectories", [])
                    if row.get("source") == "cliArg"
                }
                if reported != {str(path) for path in additional_dirs}:
                    raise ProtocolDefect("Claude did not confirm the selected launch directories")
            if resume:
                await worker._refresh_workspace(
                    Path(saved_cwd).resolve(strict=True) if saved_cwd else cwd
                )
            if checkout is not None:
                await _claude_controls.relocate_saved(
                    worker,
                    checkout,
                    lambda: bool(qualification and "resume" in qualification(None)),
                )
            if resume:
                await worker.restore_rewind_view()
                worker.goal, _ = await asyncio.to_thread(worker.history.command_state)
            if qualification and qualification(worker.qualification_settings()).intersection(
                _CHECKPOINT_REWINDS
            ):
                await worker._configure_checkpoints()
            if resume:
                await worker._restore_children()
            async with asyncio.TaskGroup() as group:
                receiver = group.create_task(worker._receive(guidance, permissions))
                try:
                    yield worker
                finally:
                    receiver.cancel()
                    if reading := worker._inventory_read:
                        reading.cancel()
                        await asyncio.gather(reading, return_exceptions=True)
        finally:
            await client.disconnect()

    async def _send(
        self,
        prompt: str,
        text: Input,
        priority: str = "next",
        *,
        operation: str = "send",
        init: ProjectInit | None = None,
        before_write: Callable[[], Awaitable[None]] | None = None,
    ) -> None:
        content = (
            await asyncio.to_thread(_claude_controls.input_content, text)
            if isinstance(text, ComposedInput)
            else text
        )
        if not self.connected:
            raise SdkUnavailable("Claude is disconnected")
        raw = text.text if isinstance(text, ComposedInput) else text
        literal_slash = operation in ("send", "steer", "queue") and raw.lstrip().startswith("/")
        if literal_slash:
            name = raw.lstrip().split(None, 1)[0][1:]
            # Explicit composer commands run through their own handler. Here the signed
            # client_composed envelope delivers literal words, including quoted commands.
            if name.casefold() not in ("compact", "goal") and (
                name in self.commands or name in self.native_command_names
            ):
                raise UnsupportedCapability("Use the dedicated control for this Claude command")
        checkpoints = self.claude_controls.file_checkpointing or any(
            self.permits(action) for action in _CHECKPOINT_REWINDS
        )
        if checkpoints or claude_requires_inference_route(operation):
            await self._load_settings()
        if not self.connected or not self.permits(operation):
            raise UnsupportedCapability("Claude input is unavailable for the current profile")
        if checkpoints:
            if not self.checkpoints_wanted or any(
                self.permits(action) for action in _CHECKPOINT_REWINDS
            ):
                await self._configure_checkpoints()
        if not self.connected or not self.permits(operation):
            raise UnsupportedCapability("Claude input is unavailable for the current profile")
        if operation in ("goal.clear", "goal.inspect") and self.busy():
            raise UnsupportedCapability(
                "Wait for the current Claude turn or explicitly interrupt it"
            )
        require_input(self.permits, operation, text)
        if init is not None:
            init.before = _project_init.instructions(init.path)
        native_prompt = claude_steer_id(prompt, text) if operation == "steer" else prompt
        if (
            native_prompt != prompt
            and await asyncio.to_thread(claude_input_digest, content) != composed_digest(text)
        ):
            raise UnsupportedCapability(
                "The encoded image input changed before dispatch", reason="attachment_input_changed"
            )
        if priority == "later":
            self.queued_payloads[prompt] = composed_digest(text)

        async def _input() -> AsyncIterator[dict[str, Any]]:
            if before_write is not None:
                await before_write()
            self.check_input_owner(prompt, operation if operation == "queue" else None)
            if self.on_input is not None:
                self.on_input(prompt)
            yield {
                "type": "user",
                "uuid": native_prompt,
                "message": {"role": "user", "content": content},
                "parent_tool_use_id": None,
                "priority": priority,
                **({"client_composed": True} if literal_slash else {}),
            }

        try:
            if init is not None:
                init.dispatched = True
            await self.client.query(_input())
        except asyncio.CancelledError:
            self.connected = False
            raise
        except self.sdk.ClaudeSDKError:
            self.connected = False
            raise SdkUnavailable("Claude worker lost its native session") from None

    @property
    def session_title(self) -> str:
        return self.history.custom_title or self.history.ai_title

    @property
    def root_id(self) -> str | None:
        return (
            self.root.id if self.root and self.root.bound and not self.root.result.done() else None
        )

    async def tool_root(self, call: str) -> str | None:
        # The native tool request and journal append travel independently.
        # Prove both the calling tool and the admitted user item in one root.
        try:
            async with asyncio.timeout(5):
                while self.connected:
                    source = await asyncio.to_thread(self.history.active_tool_turn, call)
                    if source is not None:
                        root, origin = source
                        if pending := self.pending.get(root):
                            if pending.result.done():
                                return None
                            if not await self._bind_native_input(pending):
                                return None
                            self.root = pending
                        elif origin and origin.get("kind") not in (None, "human") and self.root_id != root:
                            self._observe_root(root, origin)
                        if self.root_id == root:
                            return root
                    await asyncio.sleep(0.1)
        except TimeoutError:
            pass
        return None

    async def fork_point(self) -> dict[str, object]:
        if not self.connected or not self.permits("fork_conversation"):
            return {}
        found = await asyncio.to_thread(self.history.fork_boundary)
        if found is None:
            return {"fork_empty": True} if self.fresh_conversation and not self.root else {}
        return {"fork_point": found[0]} if found[0] else {"fork_empty": True}

    async def capture_settings(self) -> dict[str, Any]:
        await self._load_settings()
        choices = await self._model_choices()
        public = self.qualification_settings()
        public.pop("inference_route", None)
        return {**public, "model_aliases": choices}

    async def _read_settings(self) -> dict[str, Any]:
        _, reply = await _claude_controls._request(self, "get_settings")
        return reply

    async def inventory_selection(self, budget_ms: int) -> Selection:
        budget = min(100, budget_ms - 50)
        state = self.claude_controls
        if not self.connected or self.input_blocked() or state.selection_changes:
            self._inventory_snapshot = None
            return {}
        revision = state.selection_revision
        now = asyncio.get_running_loop().time()
        if self._inventory_snapshot is not None:
            seen_revision, expires, observed = self._inventory_snapshot
            if seen_revision == revision and now < expires:
                return observed
        if budget <= 0 or self._inventory_read is not None and not self._inventory_read.done():
            return {}

        expires = now + 2
        self._inventory_snapshot = (revision, expires, {})
        task = asyncio.create_task(self._read_settings())
        self._inventory_read = task
        # The request remains in the SDK's demultiplexer until reply or failure.
        # Inventory never uses the result of a read whose wait expired.
        task.add_done_callback(lambda settled: None if settled.cancelled() else settled.exception())
        done, _ = await asyncio.wait({task}, timeout=budget / 1000)
        if (
            not done or not self.connected or self.input_blocked()
            or state.selection_changes or state.selection_revision != revision
        ):
            return {}
        try:
            applied = task.result().get("applied")
        except (SdkUnavailable, ProtocolDefect, TimeoutError, OSError):
            return {}
        if not isinstance(applied, dict):
            return {}
        observed = selection(applied.get("model"), applied.get("effort"))
        self._inventory_snapshot = (revision, expires, observed)
        return observed

    async def _load_settings(self, *, pin_endpoint: bool = False) -> dict[str, Any]:
        query = self.client._query._send_control_request
        effective = await self._read_settings()
        settings = effective.get("effective")
        if (
            pin_endpoint
            and effective["applied"].get("apiProvider") == "firstParty"
            and enrolled_claude_inference_route(settings)
        ):
            # Native may reload project settings between requests in the same turn.
            self._flag_environment[CLAUDE_ENDPOINT_KEY] = CLAUDE_ENROLLED_ENDPOINT
            await query(
                {"subtype": "apply_flag_settings", "settings": {"env": self._flag_environment}}
            )
            effective = await self._read_settings()
            settings = effective.get("effective")
        self.observe_settings(effective["applied"])
        self.claude_controls.permission_limits = _claude_controls.permission_limits(effective)
        self.queue_permission_policy = ""
        if isinstance(settings, dict) and self.claude_controls.permission_limits is not None:
            policy = [self.claude_controls.permission_limits, settings.get("permissions"), settings.get("sandbox")]
            self.queue_permission_policy = hashlib.sha256(
                json.dumps(policy, sort_keys=True, separators=(",", ":")).encode()
            ).hexdigest()
        await _claude_controls.apply_permission_limits(self)
        self.enrolled_inference_route = (
            (pin_endpoint or self.enrolled_inference_route)
            and self._flag_environment.get(CLAUDE_ENDPOINT_KEY) == CLAUDE_ENROLLED_ENDPOINT
            and self.model_provider == "firstParty"
            and isinstance(settings, dict)
            and enrolled_claude_inference_route(settings)
            and settings.get("env", {}).get(CLAUDE_ENDPOINT_KEY) == CLAUDE_ENROLLED_ENDPOINT
        )
        self.checkpoints_wanted = self._checkpoints_allowed(settings)
        self.workflows_enabled = (
            isinstance(settings, dict) and settings.get("disableWorkflows") is not True
        )
        return settings if isinstance(settings, dict) else {}

    @staticmethod
    def _checkpoints_allowed(settings: Any) -> bool:
        if (
            not isinstance(settings, dict)
            or settings.get("fileCheckpointingEnabled", True) is not True
        ):
            return False
        env = settings.get("env", {})
        if not isinstance(env, dict):
            return False
        return all(
            str(value).lower() in ("", "0", "false", "off", "no")
            for value in (os.environ.get(_NO_CHECKPOINTS, ""), env.get(_NO_CHECKPOINTS, ""))
        )

    async def _configure_checkpoints(self) -> None:
        # Noninteractive Claude ignores the user's file-checkpoint preference. Its
        # session-only switch works after handshake, before the first ordinary input.
        if self.checkpoints_wanted == self.claude_controls.file_checkpointing:
            return
        requested = "true" if self.checkpoints_wanted else "false"
        query = self.client._query._send_control_request
        try:
            await query(
                {
                    "subtype": "apply_flag_settings",
                    # Native replaces the flag-level env object on this update.
                    "settings": {"env": {**self._flag_environment, _SDK_CHECKPOINTS: requested}},
                }
            )
            settings = await self._load_settings()
            if (settings.get("env") or {}).get(
                _SDK_CHECKPOINTS
            ) != requested or self.checkpoints_wanted != (requested == "true"):
                raise ProtocolDefect("Claude did not confirm its session file-checkpoint setting")
        except (asyncio.CancelledError, TimeoutError, ProtocolDefect, self.sdk.ClaudeSDKError):
            self.connected = False
            raise
        self.claude_controls.file_checkpointing = self.checkpoints_wanted

    def observe_settings(self, applied: dict[str, Any]) -> None:
        if not isinstance(applied.get("model"), str):
            raise ProtocolDefect("Claude did not report its effective model")
        self.model = applied["model"]
        self.model_provider = applied.get("apiProvider")
        self.claude_controls.effort = applied.get("effort")
        value = applied.get("ultracode")
        self.orchestration = (
            value if applied.get("ultracodeAvailable") is True and type(value) is bool else None
        )

    async def _refresh_workspace(self, expected: Path | None = None) -> None:
        # Native tools can remove the former cwd. Query this account from a stable
        # directory and identify the running SDK writer, including across worktrees.
        self.workspace_confirmed = False
        info = await self.client.get_server_info() or {}
        pid = info.get("pid")
        if type(pid) is not int or pid <= 0:
            raise SessionMismatch("Claude did not identify the SDK writer")
        try:
            rows = await claude_control.list_sessions(
                str(self.client.options.cli_path), cwd=Path.home()
            )
            row = claude_control.match_session(rows, self.thread_id, pid)
            if not row.cwd or not Path(row.cwd).is_absolute():
                raise SessionMismatch("Claude did not report its working directory")
            actual = Path(row.cwd).resolve(strict=True)
            if not actual.is_dir():
                raise SessionMismatch("Claude reported a missing working directory")
            if expected is not None and actual != expected:
                raise SessionMismatch("Claude did not enter the requested working directory")
            if actual != self.cwd:
                if self.on_workspace is not None:
                    self.on_workspace(actual)
                self.history = ClaudeSdkAdapter.session_history(self.thread_id, actual)
        except (claude_control.ClaudeControlError, OSError):
            raise SdkUnavailable("Claude could not confirm its working directory") from None
        self.cwd = actual
        self.workspace_confirmed = True

    @property
    def review_workspace(self) -> str | None:
        return str(self.cwd) if self.workspace_confirmed else None

    def qualification_settings(self) -> dict[str, object]:
        settings: dict[str, object] = {
            name: value
            for name, value in (
                ("model", self.model),
                ("model_provider", self.model_provider),
                ("effort", self.claude_controls.effort),
                ("permission_mode", self.claude_controls.mode),
                ("permission_before_plan", self.claude_controls.before_plan if self.claude_controls.mode == "plan" else None),
                ("inference_route", "enrolled" if self.enrolled_inference_route else None),
            )
            if isinstance(value, str) and value
        }
        settings["goal_builtin"] = self.commands.get("goal", {}).get("builtin") is True
        settings["manual_compaction"] = self.commands.get("compact", {}).get("builtin") is True
        settings["prompt_rewind"] = self.claude_controls.rewind_enabled and self.claude_controls.permission_limits is not None
        settings["session_policy_protocol"] = self.claude_controls.permission_limits is not None
        if self.queue_permission_policy:
            settings["queue_permission_policy"] = self.queue_permission_policy
        settings["interrupt_receipts"] = self.interrupt_receipts
        settings["mcp_oauth"] = self.claude_controls.sign_ins.observed
        return settings

    async def _model_choices(self) -> dict[str, str]:
        info = await self.client.get_server_info()
        if isinstance(info, dict):
            if self.claude_controls.mode is None:
                self.claude_controls.mode = info.get("current_permission_mode")
            if not self.catalog_ready:
                self.replace_commands(info.get("commands"))
        rows = info.get("models") if isinstance(info, dict) else None
        if not isinstance(rows, list):
            return {}
        return {
            row["value"]: row["resolvedModel"]
            for row in rows
            if isinstance(row, dict)
            and isinstance(row.get("value"), str)
            and isinstance(row.get("resolvedModel"), str)
            and row["value"] != "default"
        }

    async def models(self) -> list[str]:
        return list(await self._model_choices())

    async def select_queued_model(
        self, model: str, on_native_reply: Callable[[str], None],
    ) -> None:
        async with self.claude_controls.lock:
            if not self.connected:
                raise UnsupportedCapability("Claude model settings are unavailable")
            await self._load_settings()
            models = await self._model_choices()
            if not self.permits("model.set") or not self.permits("send"):
                raise UnsupportedCapability("Claude did not qualify a model change for this session")
            if model not in models:
                raise InvalidAgentRequest("Claude did not advertise that model choice")
            if models[model] == self.model:
                return
            await _claude_controls.set_model_or_effort(self, "model", model, on_native_reply)

    def replace_commands(self, commands: Any) -> None:
        if not isinstance(commands, list):
            return
        self.commands = {
            row["name"]: row
            for row in commands
            if isinstance(row, dict) and isinstance(row.get("name"), str) and row["name"]
        }
        self.catalog_ready = True
        self.native_command_names = self.terminal_commands | self.commands.keys()
        self.native_skills.intersection_update(self.commands)

    def commands_catalog(self) -> list[dict[str, str]]:
        catalog = []
        for name in sorted((self.commands.keys() | self.native_command_names) - {"theme"}):
            row = self.commands.get(name, {"name": name})
            catalog.append(
                {
                    key: row[key]
                    for key in ("name", "description", "argumentHint")
                    if isinstance(row.get(key), str) and row[key]
                }
            )
        return catalog

    async def page(
        self, cursor: str, direction: str = "asc", *, work_id: str = ""
    ) -> dict[str, Any]:
        native = cursor.removeprefix("row:")
        if work_id:
            child = self.tasks.child_for_work(work_id)
            if child is None:
                raise SessionMismatch("Claude work does not identify one native child")
            if native and not native.startswith(f"agent:{child}/"):
                raise SessionMismatch("The cursor belongs to another Claude child")
            if not native:
                return await self._page_child(child, "", direction)
        if native.startswith("agent:"):
            child, separator, message = native.removeprefix("agent:").partition("/")
            if not separator or not message:
                raise SessionMismatch("Invalid Claude child cursor")
            return await self._page_child(child, message, direction)
        cancelled = Event()
        try:
            return await asyncio.to_thread(self.history.page, cursor, direction, cancelled.is_set)
        except asyncio.CancelledError:
            cancelled.set()
            raise

    async def shell_source(self, native: str, turn: str, item: str) -> dict[str, Any] | None:
        history = self.history if native == self.thread_id else ClaudeSdkAdapter.session_history(native, self.cwd)
        message, sep, _ = item.partition("/")
        if sep:
            page = await asyncio.to_thread(history.page, "row:" + message, "asc")
            for row in page["blocks"]:
                if row["id"] == item and row["source"]["turn"] == turn and row["source"]["itemKind"] == "assistant":
                    return row
        return None

    async def _page_child(self, child: str, message: str, direction: str) -> dict[str, Any]:
        rows = await self._child_items(child)
        if not rows:
            return {"blocks": [], "next_cursor": ""}
        keys = list(rows)
        step = -1 if direction == "desc" else 1
        if message and message not in rows:
            raise SessionMismatch("The native Claude child item is unavailable")
        index = keys.index(message) if message else len(keys) - 1 if step == -1 else 0

        def cursor(offset: int) -> str:
            other = index + offset
            return f"row:agent:{child}/{keys[other]}" if 0 <= other < len(keys) else ""

        blocks = rows[keys[index]]
        return {
            "blocks": blocks if step == 1 else list(reversed(blocks)),
            "next_cursor": cursor(step),
            "previous_cursor": cursor(-step),
        }

    def live_blocks(self) -> list[dict[str, Any]]:
        return [stream.row for stream in self.streams.values()]

    async def restore_rewind_view(self) -> None:
        removed = await asyncio.to_thread(self.history.rewind_removed)
        if removed:
            await self.rewind_view(removed)

    async def _retained_work(
        self,
    ) -> tuple[dict[str, str], list[dict[str, Any]], bool]:
        children, packets, complete = await asyncio.to_thread(self.history.retained_work)
        retained = self.session.review_view.child_scopes(self.thread_id)
        for child, scope in children.items():
            if scope == f"agent:{child}":
                children[child] = self.tasks.agent_owners.get(child) or retained.get(child) or scope
        return children, packets, complete

    async def rewind_view(self, removed: set[str]) -> None:
        view = self.session.review_view
        children, complete = self.cut_children, True
        if removed:
            children, _, complete = await self._retained_work()
        kept_work: set[str] = set()
        removed_work: set[str] = set()
        if children is not None:
            kept_work.update(children.values())
            for child, work in self.tasks.agent_owners.items():
                if child in children:
                    kept_work.add(work)
                else:
                    removed_work.add(work)

        def discarded(position: tuple[str, ...]) -> bool:
            provider, thread, turn, item, *_ = position
            if provider != "claude" or thread != self.thread_id:
                return False
            source = item.removeprefix("live:").partition("/")[0]
            if turn in removed or source in removed:
                return True
            if children is None:
                return False
            if source.startswith("agent:"):
                return source.removeprefix("agent:") not in children
            return (
                turn in removed_work or turn.startswith("agent:") or "/agent/" in turn
            ) and turn not in kept_work

        async with view.lock:
            if not complete:
                view.note_gap("provider_projection_unverified")
            self.cut_children = children
            if children is not None:
                for child, work in tuple(self.tasks.agent_owners.items()):
                    if child not in children:
                        del self.tasks.agent_owners[child]
                        self.tasks.rows.pop(work, None)
                        self.tasks.stoppable.pop(work, None)
                        self.tasks.background.discard(work)
                self.tasks.tool_owners = {
                    tool: work
                    for tool, work in self.tasks.tool_owners.items()
                    if work in self.tasks.rows
                }
            for windows in (self.displaced_streams, self.streams):
                for scope, stream in tuple(windows.items()):
                    row = stream.row
                    source = row["source"]
                    if discarded(("claude", self.thread_id, source["turn"], row["id"])):
                        del windows[scope]
            view.invalidate(
                discarded,
                kept_children=(self.thread_id, set(children)) if children is not None else None,
            )

    async def _child_items(self, child: str) -> dict[str, list[dict[str, Any]]]:
        children = self.cut_children
        if children is not None or child not in self.tasks.agent_owners:
            if children is None or child not in children:
                children, _, _ = await self._retained_work()
                if child not in children:
                    raise SessionMismatch("The Claude child is outside the retained branch")
            members = await asyncio.to_thread(
                self.sdk.list_subagents, self.thread_id, str(self.cwd)
            )
            if members.count(child) != 1:
                raise SessionMismatch("The native Claude child is not unique")
        messages = await asyncio.to_thread(
            self.sdk.get_subagent_messages, self.thread_id, child, str(self.cwd)
        )
        owner = self.tasks.agent_owners.get(child) or (children or {}).get(child)
        if owner is None:
            owner = "agent:" + child
        return await asyncio.to_thread(self.history.child_records, child, owner, messages)

    async def _restore_children(self) -> None:
        # The SDK lists files left by any branch. The retained parent call and
        # result establish which child scopes can be reopened.
        try:
            retained = await asyncio.to_thread(
                self.sdk.list_subagents, self.thread_id, str(self.cwd)
            )
            children, packets, complete = await self._retained_work()
            if not complete:
                self.session.review_view.note_gap("provider_projection_unverified")
            for packet in packets:
                self.tasks.update_task(packet)
        except (OSError, ValueError):
            self.session.review_view.note_gap("provider_projection_unverified")
            return
        for child, count in Counter(retained).items():
            if count != 1:
                self.session.review_view.note_gap("provider_projection_unverified")
                continue
            if self.cut_children is not None and child not in self.cut_children:
                continue
            if child not in self.tasks.agent_owners and (key := children.get(child)) is not None:
                self.tasks.rows[key] = {
                    "id": key,
                    "kind": "subagent",
                    "state": "retained",
                    "label": child,
                }
                self.tasks.agent_owners[child] = key

    def work(self) -> list[dict[str, str]]:
        rows = self.tasks.visible()
        if self.goal:
            goal = self.goal.copy()
            if goal["state"] == "active" and not self.busy():
                if self.failed_goal_turn == goal["id"]:
                    goal["state"] = "waiting after a provider error"
                elif self.deferred_goal is not None:
                    occurrence, tasks = self.deferred_goal
                    if occurrence == goal["id"] and not tasks.isdisjoint(
                        self.tasks.goal_deferring_tasks()
                    ):
                        goal["state"] = "waiting for background work"
            rows.append(goal)
        if root := self.root_id:
            rows.insert(0, {"kind": "turn", "id": root, "state": "running"})
        return rows

    async def work_inspection(self, scope: str) -> dict[str, Any]:
        return await self.tasks.inspect(self, scope)

    def _has_project_init(self) -> bool:
        return self.commands.get("init", {}).get("builtin") is True

    def delegation_modes(self) -> dict[str, str] | None:
        state = self.claude_controls
        mode = state.mode or _claude_controls._info(self).get("current_permission_mode")
        active = state.before_plan if mode == "plan" else mode
        permission = next((key for key, value in _claude_controls._PERMISSION_MODES.items() if value == active), None)
        if permission and not state.interaction_unconfirmed:
            return {"permission": permission, "interaction": "plan" if mode == "plan" else "default"}
        return None

    def available_actions(self) -> list[dict[str, Any]]:
        if not self.connected:
            return []
        actions = [workflow_start_offer(self)]
        actions.extend(command_actions(self))
        if (
            self._has_project_init()
            and _claude_controls._idle(self)
            and (cwd := self.review_workspace)
        ):
            offer = _project_init.offer(self.thread_id, cwd)
            offer["label"] = "Run /init (initialize or update project instructions)"
            actions.append(offer)
        if self.interrupt_receipts and self.busy():
            actions.append(
                {"operation": "session.interrupt", "target": self.thread_id, "scope": "session"}
            )
        actions.extend(
            {"operation": "work.stop", "target": key, "_grant": work_stop_grant(self.tasks, key)}
            for key in self.tasks.stoppable
        )
        actions.extend(
            {"operation": "background.stop", "target": key, "label": "Stop background shell"}
            for key in self.tasks.background_shells()
        )
        actions.extend(
            {"operation": "workflow.save", "target": key, "choices": WORKFLOW_LOCATIONS}
            for key, receipt in self.workflow_receipts.items()
            if "scriptSha256" in receipt
        )
        return [*actions, *_claude_controls.available(self)]

    async def act(
        self,
        operation: str,
        target_id: str,
        args: dict[str, Any],
        on_native_reply: Callable[[str], None] | None = None,
    ) -> str:
        if operation == "session.interrupt":
            if args or target_id != self.thread_id:
                raise InvalidAgentRequest(
                    "Interrupt takes the exact Claude session and no arguments"
                )
            return await self._interrupt_session(on_native_reply=on_native_reply)
        if operation in ("workflow.start", "workflow.save", "work.stop", "background.stop"):
            return await control_work(self, operation, target_id, args, _STEER_CUSTODY_SECONDS)
        if operation in (
            "goal.set",
            "goal.clear",
            "input.skill",
            "skills.reload",
            *SESSION_DIAGNOSTICS,
        ):
            return await run_command(self, operation, target_id, args, _STEER_CUSTODY_SECONDS)
        return await _claude_controls.apply(self, operation, target_id, args, on_native_reply)

    async def inspect_goal(self, target: str) -> tuple[str, str]:
        async with self.claude_controls.lock:
            if not any(row["operation"] == "goal.inspect" and row["target"] == target and not row.get("reason")
                       for row in command_actions(self)) or not self.permits("goal.inspect"):
                raise UnsupportedCapability("Claude goal status is unavailable")
            native, report = await self.command_report("goal", "", "goal.inspect")
            if report == "No goal set. Usage: `/goal <condition>`":
                return native, "no goal is set"
            for label, status in (("Goal active: ", "active"), ("Goal paused: ", "paused")):
                if report.startswith(label):
                    return native, f"{status} · {report.removeprefix(label)}"
            raise ProtocolDefect("Claude did not confirm its goal status")

    def goal_turn_stoppable(self) -> bool:
        # Claude interrupts the session. A second input already in native custody
        # can become its foreground before the interrupt arrives.
        return bool(
            self.root_id and self.steering is None
            and not (self.native_queue or self.queued_payloads or self.unowned)
            and all(root is self.root or root.result.done() for root in self.pending.values())
        )

    async def rewind_prompt(self, turn: str, item: str) -> tuple[str, set[str]]:
        async with self.claude_controls.lock:
            base = await asyncio.to_thread(self.history.rewind_base, turn)
            if base is None or item != f"{turn}/0":
                reason = "the selected prompt is no longer on this Claude branch"
                raise UnsupportedCapability(reason, reason=reason)
            return await _claude_controls._rewind(self, "message.edit", {
                "target_message_uuid": turn, "last_seen_user_message_uuid": base[0],
            })

    async def stop_goal_turn(self, root: str, goal: list[Any]) -> str:
        return await self._interrupt_session(expected_root=root, expected_goal=goal)

    async def clear_selected_goal(self, action: str, goal: list[Any]) -> str:
        return await run_command(
            self, "goal.clear", self.thread_id, {}, _STEER_CUSTODY_SECONDS,
            input_id=action, expected_goal=goal,
        )

    async def goal_clear_receipt(self, action: str, goal: list[Any]) -> str | None:
        from ._claude_commands import confirmed_goal_clear

        try:
            _, row = await asyncio.to_thread(self.history.command_state, action)
        except _INIT_JOURNAL_ERRORS:
            return None
        return row["uuid"] if confirmed_goal_clear(row, goal) else None

    async def _interrupt_session(
        self, *, on_native_reply: Callable[[str], None] | None = None,
        expected_root: str = "", expected_goal: list[Any] | None = None,
    ) -> str:
        async with self.claude_controls.lock:
            if not self.connected or not self.interrupt_receipts or not self.permits("session.interrupt"):
                raise UnsupportedCapability("Claude session interrupt is unavailable")
            if expected_root and (
                not self.goal_turn_stoppable() or self.root_id != expected_root
                or not self.goal or self.goal.get("state") != "active"
                or [self.goal["id"], self.goal["label"]] != expected_goal
                or not self.permits("goal.clear")
            ):
                raise UnsupportedCapability("the active goal turn changed")
            receipt, effect = await _claude_controls._request(self, "interrupt")
        if on_native_reply:
            on_native_reply(receipt)
        waiting = effect.get("still_queued")
        if not isinstance(waiting, list) or not all(isinstance(item, str) for item in waiting) or effect.get("cancelled", []) != []:
            raise ProtocolDefect("Claude did not confirm the queue-preserving session interrupt")
        return receipt

    async def steer(self, text: Input, action: str) -> tuple[str, str] | None:
        original = self.root
        if (
            original is None
            or original.result.done()
            or self.steering is not None
            or self.claude_controls.lock.locked()
            or not self.permits("steer")
            or (bool(self.unowned) and not original.observed)
            or not self.connected
        ):
            return None
        native = claude_steer_id(action, text)
        steering = self.steering = _Steer(native)
        expected = text if isinstance(text, ComposedInput) else None
        digest = composed_digest(expected) if expected is not None else None
        try:
            async with asyncio.timeout(_STEER_CUSTODY_SECONDS):
                async with self.claude_controls.lock:
                    await self._send(action, text, operation="steer")
                await steering.changed.wait()
                while self.connected:
                    # The exact command can finish before its canonical journal row is readable.
                    # Keep the existing custody deadline across both native observations.
                    position = await asyncio.to_thread(
                        self.history.delivery_position, action, digest, expected
                    )
                    if position:
                        root_id, _ = position
                        receiving = original if root_id == original.id else self.pending.get(root_id)
                        if not receiving and root_id not in self.completed:
                            receiving = self._observe_root(root_id)
                        if receiving:
                            receiving.steered.add(native)
                            self.unowned.discard(native)
                            if steering.result is not None and not receiving.result.done():
                                outcome = self._for_root(receiving, steering.result)
                                if outcome is not None:
                                    self._finish(receiving, outcome)
                        return position
                    if steering.refused:
                        break
                    await asyncio.sleep(0.1)
            raise ProtocolDefect("Claude did not prove the delivered user item")
        except (TimeoutError, ProtocolDefect, SdkUnavailable):
            # No new input may overtake a native command of unknown disposition.
            self.connected = False
            raise
        finally:
            self.steering = None

    async def interrupt(self, expected: str | None = None) -> None:
        if expected and self.root_id != expected:
            raise ValueError("turn ended")
        if self.root is not None or self.busy():
            try:
                await self.client.interrupt()
            except self.sdk.ClaudeSDKError:
                raise SdkUnavailable("Claude worker lost its native session") from None

    def busy(self) -> bool:
        return (
            bool(self.unowned) or self.synthetic or bool(self.root and not self.root.result.done())
        )

    def input_blocked(self) -> bool:
        return self.claude_controls.lock.locked()

    async def prepare_restart(self) -> None:
        root = self.root
        if not self.connected or not self.workspace_confirmed:
            raise UnsupportedCapability("Claude is unavailable for restart")
        async with self.claude_controls.lock:
            saved = await asyncio.to_thread(self.sdk.get_session_info, self.thread_id, str(self.cwd))
            journal = await asyncio.to_thread(self.history.locate, self.thread_id, str(self.cwd))
            self.restart_empty = (
                self.fresh_conversation and not self.pending and not self.completed
                and saved is None and journal is None
            )
            if not self.restart_empty and (
                saved is None or saved.session_id != self.thread_id or journal is None
            ):
                raise UnsupportedCapability("Claude conversation is not saved here", reason="conversation_not_saved")
            if self.native_queue or self.steering or any(not pending.bound for pending in self.pending.values()):
                raise UnsupportedCapability("Claude input is still being admitted", reason="unsettled_input")
            if self.busy() and (not root or self.root_id != root.id):
                raise UnsupportedCapability("Another Claude turn is still active", reason="work_pending")
            if root and self.root_id == root.id:
                await self.interrupt(root.id)
                async with asyncio.timeout(8):
                    outcome = await asyncio.shield(root.result)
                if outcome.state == "unknown":
                    raise ProtocolDefect("Claude did not confirm that the selected turn ended")
                if self.busy():
                    if outcome.state == "interrupted":
                        raise IncompleteNativeAction(root.id, partial=True)
                    raise UnsupportedCapability("Another Claude turn is still active", reason="work_pending")

    async def refresh_restart_catalog(self, executable: Path) -> None:
        from ._claude_trust import workspace_trusted

        if not await asyncio.to_thread(workspace_trusted, self.cwd, session_home=self.session_home):
            raise UnsupportedCapability("Claude workspace trust changed", reason="workspace_trust_required")
        # Initialize a nonpersistent discovery client without attaching to any
        # conversation or running its session hooks.
        environment = {
            **self.client.options.env,
            **_STARTUP_ENV,
            "ENABLE_CLAUDEAI_MCP_SERVERS": "false",
            "CLAUDE_CODE_AUTO_CONNECT_IDE": "0",
            "CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL": "1",
        }
        probe = self.sdk.ClaudeAgentOptions(
            cli_path=executable,
            cwd=self.cwd,
            add_dirs=self.client.options.add_dirs,
            setting_sources=self.client.options.setting_sources,
            settings=json.dumps({"disableAllHooks": True, "env": _STARTUP_ENV}),
            env=environment,
            tools=[],
            strict_mcp_config=True,
            mcp_servers={},
            extra_args={"no-session-persistence": None},
        )
        client = session_client(probe, self.cwd if self.session_home else None)
        try:
            await client.connect()
            info = await client.get_server_info() or {}
            commands = info.get("commands")
            if not isinstance(commands, list):
                raise ProtocolDefect("Claude did not return its workspace commands")
            self.terminal_commands = set()
            self.replace_commands(commands)
        except self.sdk.ClaudeSDKError:
            raise SdkUnavailable("Claude extension discovery is unavailable") from None
        finally:
            await client.disconnect()

    async def retire_if_idle(self) -> bool:
        # SDK disconnect terminates its process. Its foreground idle state and
        # background-task snapshots provide no atomic drain or handoff receipt.
        return False

    async def close_selected(self) -> bool:
        # EOF alone can wait for the active turn or its pending approval.
        return await self.client.close_selected_process(interrupt=self.busy())

    async def delivery_position(
        self, action: str, expected: ComposedInput | None = None, root_hint: str = ""
    ) -> tuple[str, str] | None:
        # Claude may keep a steer for a later turn. Its journal identifies the receiver.
        digest = composed_digest(expected) if expected else None
        return await asyncio.to_thread(self.history.delivery_position, action, digest, expected)

    async def queued_item(
        self, action: str, payload_sha256: str, expected: ComposedInput | None = None
    ) -> str | None:
        if (
            (expected is None or composed_digest(expected) == payload_sha256)
            and action in self.native_queue
            and self.queued_payloads.get(action) == payload_sha256
        ):
            return action
        return None

    async def recall_queued(
        self, action: str, payload_sha256: str, expected: ComposedInput | None = None
    ) -> str | None:
        async with self.claude_controls.lock:
            if not self.connected or not self.permits("queue.recall"):
                raise UnsupportedCapability("Claude queue recall is unavailable")
            if not await self.queued_item(action, payload_sha256, expected):
                return None
            _, effect = await _claude_controls._request(
                self, "cancel_async_message", message_uuid=action
            )
            if effect.get("cancelled") is True and effect.get("message_uuid") == action:
                return action
            if effect.get("cancelled") is False and "message_uuid" not in effect:
                return None
            raise ProtocolDefect("Claude did not confirm withdrawal of this exact queued message")

    async def prior_inputs(
        self, home: Path, account: str, threads: dict[str, InputBindings], project: str | None
    ) -> tuple[list[TimedInput], bool]:
        def read() -> tuple[list[TimedInput], bool]:
            # The SDK title catalog can omit a session with a long first message.
            # The account-bound admission and its uniquely located native journal own recall.
            journals: dict[str, list[Path]] = {}
            for path in (home / "projects").glob("*/*.jsonl"):
                if path.stem in threads:
                    journals.setdefault(path.stem, []).append(path)
            matches: list[TimedInput] = []
            partial = False
            for thread, paths in journals.items():
                if len(paths) != 1:
                    partial = True
                    continue
                if (home / ".provider-runtime" / "archive-internal" / thread).is_file():
                    continue
                history = (
                    self.history
                    if thread == self.thread_id
                    else ClaudeSdkAdapter.session_history(thread, self.cwd)
                )
                try:
                    found, limited = history.prior_inputs(paths[0], threads[thread], project)
                except FileNotFoundError:
                    # Deletion or relocation crossed the native catalog read.
                    partial = True
                    continue
                matches.extend(found)
                partial |= limited
            return sorted(matches, key=lambda item: item[0], reverse=True), partial

        return await asyncio.to_thread(read)

    async def delivery_status(
        self, action: str, root: str, expected: ComposedInput | None = None
    ) -> str | None:
        position = await self.delivery_position(action, expected)
        if not position or position[0] != root or not position[1]:
            return None
        return "accepted" if root in (action, claude_steer_id(action, expected)) else "steered"

    async def run(
        self,
        text: Input,
        admitted: Callable[[str, str], None],
        action: str | None = None,
    ) -> Outcome:
        if self.busy() or self.claude_controls.lock.locked():
            return Outcome("failed", "busy")
        return await self._submit(text, action or str(uuid4()), admitted, "next")

    async def initialize_project(
        self,
        args: dict[str, Any],
        action: str,
        on_native_reply: Callable[[str], None],
        *,
        preset_target: str = "",
    ) -> tuple[str, str, str]:
        if preset_target:
            raise UnsupportedCapability("Claude has no project initialization presets")
        path = _project_init.selected_file(args, self.review_workspace, "CLAUDE.md")
        init = ProjectInit(path)
        item = ""

        def admitted(_root: str, native: str) -> None:
            nonlocal item
            item = native
            on_native_reply(native)

        try:
            outcome = await self._submit("/init", action, admitted, "next", init=init)
        except SdkUnavailable:
            if not init.dispatched:
                raise
            outcome = Outcome("unknown", "provider_lost")
        if not init.dispatched:
            raise UnsupportedCapability("The provider refused project initialization")
        if item and not init.shared_turn and self.review_workspace == str(path.parent):
            try:
                results = await asyncio.to_thread(
                    self.history.project_init_results, action, path.parent
                )
            except _INIT_JOURNAL_ERRORS:
                init.journal_unavailable = True
            else:
                for name, _, result, command in results:
                    init.observe(name, result, command)
        return init.readback(outcome, item)

    async def compact_boundary(self, action: str) -> str | None:
        return await asyncio.to_thread(self.history.compact_boundary, action)

    async def compact(
        self, action: str, instructions: str, completed: Callable[[str, str], None]
    ) -> None:
        boundary = await _claude_controls.apply(
            self,
            "compact",
            self.thread_id,
            {"instructions": instructions} if instructions else {},
            compact_id=action,
        )
        # Native init and result named this exact command uuid around a manual compaction boundary.
        completed(action, boundary)

    async def enqueue(
        self, text: Input, action: str, admitted: Callable[[str, str], None]
    ) -> Outcome:
        return await self._submit(text, action, admitted, "later")

    async def _submit(
        self,
        text: Input,
        action: str,
        admitted: Callable[[str, str], None],
        priority: str,
        *,
        init: ProjectInit | None = None,
    ) -> Outcome:
        root = _Root(asyncio.get_running_loop().create_future(), admitted, action, init=init)
        if isinstance(text, ComposedInput):
            root.input_digest = composed_digest(text)
        try:
            async with self.claude_controls.lock:
                operation = "queue" if priority == "later" else "send"
                if init is not None:
                    operation = _project_init.OPERATION
                    if not self._has_project_init() or not _claude_controls._idle(self):
                        raise UnsupportedCapability(
                            "Claude project initialization is unavailable now"
                        )
                    await self._refresh_workspace(init.path.parent)
                    if self.cwd != init.path.parent or not _claude_controls._idle(self):
                        raise UnsupportedCapability(
                            "Claude work or project changed before initialization"
                        )
                if not self.connected or not self.permits(operation):
                    return Outcome("failed", "provider_refused")
                if priority == "next" and self.busy():
                    return Outcome("failed", "busy")
                self.pending[action] = root
                if priority == "next":
                    self.root = root
                try:
                    await self._send(action, text, priority, operation=operation, init=init)
                except UnsupportedCapability as error:
                    if init is not None or error.reason == "workspace_changed":
                        raise
                    return Outcome("failed", "provider_refused")
            try:
                result = await root.result
            except SdkUnavailable:
                if init is None:
                    raise
                # The native journal can still witness the initiating item.
                result = Outcome("unknown", "provider_lost")
            if not root.bound:
                try:
                    position = await asyncio.to_thread(
                        self.history.delivery_position, action, root.input_digest
                    )
                except _INIT_JOURNAL_ERRORS:
                    if init is None:
                        raise
                    init.journal_unavailable = True
                    return result
                if position and position[0] == action:
                    admitted(*position)
                elif init is None or result.state != "unknown":
                    raise ProtocolDefect("Claude did not prove the initiating user item")
            return result
        finally:
            if init is not None:
                init.shared_turn = bool(root.steered or self.steering)
            self.pending.pop(action, None)
            if self.root is root:
                self.root = None

    async def result_for_turn(self, root: str) -> Outcome:
        pending = self.pending.get(root)
        if pending is not None:
            return await asyncio.shield(pending.result)
        return self.completed.get(root, Outcome("unknown", "provider_result_unavailable"))

    def _observe_root(self, root_id: str, origin: dict[str, Any] | None = None) -> _Root:
        root = _Root(
            asyncio.get_running_loop().create_future(),
            lambda *_: None,
            root_id,
            bound=True,
            origin=origin,
            observed=True,
        )
        self.pending[root_id] = self.root = root
        self.session.review_view.observe_run(self.thread_id, root.id, "running")
        return root

    async def _bind_native_input(self, root: _Root) -> bool:
        if root.bound:
            return True
        position = await asyncio.to_thread(self.history.delivery_position, root.id, root.input_digest)
        if (
            not position
            or position[0] != root.id
            or self.pending.get(root.id) is not root
            or root.result.done()
        ):
            return False
        # Another SDK frame may have published this same admission during the read.
        if not root.bound:
            root.admitted(*position)
            root.bound = True
            if self.root is root:
                self.session.review_view.observe_run(self.thread_id, root.id, "running")
        return True

    async def _await_native_root(self, item: str = "", pending: _Root | None = None) -> None:
        # SDK events and the main journal flush independently. A tool can keep
        # the next frame waiting for the whole turn. Publish the exact native root.
        try:
            while self.connected:
                if pending is not None:
                    if (
                        self.root is not pending
                        or pending.result.done()
                        or await self._bind_native_input(pending)
                    ):
                        return
                else:
                    if not self.synthetic or self.root is not None:
                        return
                    active = await asyncio.to_thread(self.history.active_automatic, item)
                    if not self.synthetic or self.root is not None:
                        return
                    if active and active[0] not in self.completed:
                        self._observe_root(*active)
                        return
                await asyncio.sleep(0.15)
        except _INIT_JOURNAL_ERRORS:
            self.session.review_view.note_gap("provider_projection_unverified")

    def _finish(self, root: _Root, outcome: Outcome) -> None:
        self.completed[root.id] = outcome
        # Accepted results are sealed by the worker. Bridge its handoff to independent steers.
        if len(self.completed) > 32:
            self.completed.popitem(last=False)
        root.result.set_result(outcome)
        if root.observed:
            self.pending.pop(root.id, None)
            if self.root is root:
                self.root = None

    async def _receive(
        self, guidance: ClaudeApprovalGuidance, permissions: ClaudePermissionRequests
    ) -> None:
        try:
            await self._read_stream(guidance, permissions)
        except Exception:
            self._show_output("provider connection lost", state="failed")
            self.session.review_view.note_gap("provider_connection_lost")
        else:
            self.session.review_view.note_gap("provider_connection_lost")
        finally:
            self.connected = False
            for windows in (self.displaced_streams, self.streams):
                for stream in windows.values():
                    self._retain_partial(stream)
                windows.clear()
            self._end_hooks()
            for request in tuple(self.request_rows):
                self._settle_request_row(request, "")
            if self._root_observer is not None:
                self._root_observer.cancel()
                await asyncio.gather(self._root_observer, return_exceptions=True)
            guidance.disconnected()
            self.changed.set()
            if self.steering:
                self.steering.changed.set()
            for root in self.pending.values():
                if not root.result.done():
                    if root.bound and self.root is root:
                        self.session.review_view.observe_run(self.thread_id, root.id, "disconnected")
                    if root.observed:
                        root.result.set_result(Outcome("unknown", "provider_lost"))
                    else:
                        root.result.set_exception(SdkUnavailable("Claude ended the result stream"))

    async def _read_stream(
        self, guidance: ClaudeApprovalGuidance, permissions: ClaudePermissionRequests
    ) -> None:
        deferred: dict[str, _UnboundMessage] = {}
        try:
            await self._consume_stream(guidance, permissions, deferred)
        finally:
            app = self.session.review_view.history
            if deferred and app is not None and app.native == self.thread_id:
                try:
                    # The journal can flush between the final result and EOF.
                    await self._save_deferred_messages(app, deferred, [], None)
                finally:
                    orphaned = [slot for slot in app.reserved_positions if slot.rsplit("/", 1)[0] in deferred]
                    if orphaned:
                        for slot in orphaned:
                            del app.reserved_positions[slot]
                        self.session.review_view.note_gap("provider_projection_unverified")

    async def _consume_stream(
        self, guidance: ClaudeApprovalGuidance, permissions: ClaudePermissionRequests,
        deferred: dict[str, _UnboundMessage],
    ) -> None:
        # The pinned SDK's typed decoder drops command receipts, workflow detail and origin.
        query = self.client._query
        assert query is not None
        error_item = ""
        suggestion_root = ""
        async for message in query.receive_messages():
            kind = message.get("type")
            thread = message.get("session_id")
            if thread and thread != self.thread_id:
                if kind == "system" and message.get("subtype") == "init":
                    raise SessionMismatch("Claude opened a different conversation")
                continue
            if thread != self.thread_id:
                continue
            if kind == "prompt_suggestion":
                from ._prompt_suggestions import hint_text

                text = hint_text(message.get("suggestion"))
                if (
                    suggestion_root and not self.busy() and not message.get("parent_tool_use_id")
                    and not message.get("agent_id") and text
                ):
                    self.prompt_suggestion = (suggestion_root, text)
                await self._display(message, [suggestion_root] if suggestion_root else [], "")
                continue
            if kind == "user" and not message.get("isReplay"):
                guidance.tool_result(message)
            _claude_controls.observe(self, message)
            if kind == "system" and message.get("subtype") == "commands_changed":
                self.replace_commands(message.get("commands"))
            if kind == "system" and message.get("subtype") == "init":
                self.terminal_commands = {
                    name
                    for name in message.get("terminal_slash_commands", ())
                    if isinstance(name, str)
                }
                if any(
                    isinstance(server, dict) and server.get("status") in ("needs-auth", "pending")
                    for server in message.get("mcp_servers") or ()
                ):
                    self.claude_controls.sign_ins.pending = True
                self.mcp_app_capabilities = set(message.get("capabilities") or ())
                self.interrupt_receipts = "interrupt_receipt_v1" in self.mcp_app_capabilities
                self.native_command_names = {
                    name
                    for field in ("slash_commands", "terminal_slash_commands", "skills")
                    for name in message.get(field, ())
                    if isinstance(name, str)
                }
                self.native_skills = {
                    name for name in message.get("skills", ()) if isinstance(name, str)
                }
            if (
                kind == "system"
                and message.get("subtype") == "init"
                and isinstance(message.get("permissionMode"), str)
            ):
                observed_mode = message["permissionMode"]
                if observed_mode == "plan" and self.claude_controls.mode != "plan":
                    self.claude_controls.before_plan = self.claude_controls.mode
                self.claude_controls.mode = observed_mode
            nested = bool(message.get("agent_id") or message.get("parent_tool_use_id"))
            tool = message.get("tool_use_result")
            if (
                not nested
                and not message.get("isReplay")
                and (
                    kind == "user"
                    and isinstance(tool, dict)
                    and "worktreePath" in tool
                    or kind == "system"
                    and message.get("subtype") == "init"
                    and isinstance(message.get("cwd"), str)
                    and message["cwd"] != str(self.cwd)
                    or kind == "result"
                    and not self.workspace_confirmed
                )
            ):
                try:
                    await self._refresh_workspace()
                except (SessionMismatch, SdkUnavailable):
                    # The conversation can finish while its directory is unknown.
                    # A subsequent root result or workspace event checks again.
                    pass
            echoes = message.get("user_message_uuids")
            if not isinstance(echoes, list):
                echoes = (
                    [message.get("user_message_uuid")] if message.get("user_message_uuid") else []
                )
            automatic = self.root if self.root and self.root.origin else None
            origin = message.get("origin") or {}
            if not nested and not message.get("isReplay") and kind == "stream_event":
                event = message.get("event") or {}
                if event.get("type") == "message_start":
                    message_id = (event.get("message") or {}).get("id")
                    root = self.root.id if self.root else ""
                    if root and (not echoes or root in echoes) and isinstance(message_id, str):
                        self.context_request = (root, message_id, int(time() * 1000))
            if (
                not nested
                and not echoes
                and kind == "stream_event"
                and (message.get("event") or {}).get("type") == "message_start"
            ):
                self.synthetic = True
            if (
                not nested
                and self.root is None
                and not message.get("isReplay")
                and (
                    kind == "assistant"
                    and self.synthetic
                    or kind == "user"
                    and origin.get("kind") not in (None, "human")
                )
                and isinstance(item := message.get("uuid"), str)
            ):
                self.synthetic = True
                active = await asyncio.to_thread(self.history.active_automatic, item)
                if active and active[0] not in self.completed:
                    automatic = self._observe_root(*active)
                else:
                    if self._root_observer is not None:
                        self._root_observer.cancel()
                    self._root_observer = asyncio.create_task(self._await_native_root(item))
            auto_result = bool(
                automatic
                and automatic.origin
                and automatic.origin.get("runId")
                and automatic.origin["runId"] == origin.get("runId")
                and automatic.origin.get("kind") == origin.get("kind")
            )
            key = ""
            if kind == "system":
                key = self.tasks.apply(message)
                permissions.system_projected += 1
            if key:
                for child, work in self.tasks.agent_owners.items():
                    if work == key or work.startswith(key + "/agent/"):
                        self.session.review_view.remember_child_scope(self.thread_id, child, work)
            display_roots = echoes or ([automatic.id] if automatic else [])
            app = self.session.review_view.history
            projected_final = None
            if not display_roots and not nested and kind in ("user", "assistant"):
                if isinstance(item := message.get("uuid"), str):
                    turn = await asyncio.to_thread(self.history.turn_for_item, item)
                    if turn:
                        display_roots = [turn]
                    elif (
                        item and item not in deferred and not message.get("isReplay")
                        and not _private_assistant(message) and not message.get("run_id")
                        and app is not None and app.native == self.thread_id
                    ):
                        native_message = message.get("message") or {}
                        rows = content_blocks(
                            self.thread_id, "", item, kind, native_message.get("content"),
                            tool_result=message.get("tool_use_result"),
                            timestamp=message.get("timestamp"), observed=True,
                        )
                        if rows:
                            app.reserve_positions([r["id"] for r in rows])
                            model_id = native_message.get("id")
                            deferred[item] = _UnboundMessage(
                                model_id if kind == "assistant" and isinstance(model_id, str) else None,
                                rows, getattr(message, "raw", None),
                            )
            if (kind == "result" and not nested and not message.get("isReplay") and deferred
                    and app is not None and app.native == self.thread_id):
                projected_final = await self._save_deferred_messages(app, deferred, echoes, message.get("begun_message_ids"))
            await self._display(message, display_roots, key or self.tasks.owner(message), projected_final)
            self.changed.set()
            self.changed = asyncio.Event()
            if nested:
                continue
            self._observe_attention(message)
            if (
                kind == "assistant"
                and not message.get("isReplay")
                and message.get("error")
                and isinstance(item := message.get("uuid"), str)
            ):
                error_item = item
            command = message.get("command_uuid") if kind == "command_lifecycle" else None
            state = message.get("state") if command else None
            if isinstance(command, str):
                if state == "queued" and command in self.queued_payloads:
                    self.native_queue.add(command)
                elif state in ("started", "completed", "cancelled", "discarded", "refused"):
                    self.native_queue.discard(command)
                    self.queued_payloads.pop(command, None)
            root = self.pending.get(command) if command else None
            if state == "started" and isinstance(command, str):
                if root is not None:
                    self.root = root
                else:
                    self.unowned.add(command)
            if isinstance(command, str) and state in (
                "completed",
                "cancelled",
                "discarded",
                "refused",
            ):
                self.unowned.discard(command)
                if root and not root.result.done() and state != "completed":
                    root.result.set_exception(ProtocolDefect("Claude did not deliver the command"))
            if (
                not nested
                and self.root is not None
                and not self.root.bound
                and not self.root.result.done()
                and kind in ("stream_event", "assistant", "user", "command_lifecycle")
                and (self._root_observer is None or self._root_observer.done())
            ):
                self._root_observer = asyncio.create_task(self._await_native_root(pending=self.root))
            if kind == "result":
                if not nested:
                    suggestion_root = ""
                self.synthetic = False
                if self._root_observer is not None:
                    self._root_observer.cancel()
                    self._root_observer = None
                self.unowned.difference_update(echoes)
                await self._observe_goal_result(message, error_item)
                sign_ins = self.claude_controls.sign_ins
                if not nested and (sign_ins.pending or sign_ins.servers):
                    await sign_ins.discover(self, announce=True)
                error_item = ""
            if (steering := self.steering) and (
                command == steering.action
                or kind == "user"
                and message.get("uuid") == steering.action
                or steering.action in echoes
            ):
                steering.refused |= state in ("cancelled", "discarded", "refused")
                if kind == "result":
                    steering.result = message
                steering.changed.set()
            relevant = set(echoes)
            if automatic and auto_result:
                relevant.add(automatic.id)
            if kind == "user" and message.get("isReplay"):
                relevant.add(message.get("uuid"))
            for root in tuple(self.pending.values()):
                if not relevant.intersection({root.id, *root.steered}) or root.result.done():
                    continue
                await self._bind_native_input(root)
                outcome = self._for_root(root, message, automatic is root and auto_result)
                if outcome is not None:
                    if not root.observed and outcome.state == "answered":
                        suggestion_root = root.id
                    self.session.review_view.observe_run(
                        self.thread_id,
                        root.id,
                        outcome.state,
                        limit=outcome.reason if outcome.reason == "rate_limited" else "",
                        reset=self.attention.get("resets_at")
                        if self.attention and self.attention["kind"] == "usage_limit"
                        else None,
                    )
                    self._finish(root, outcome)

    async def _save_deferred_messages(
        self, app: AppHistory, deferred: dict[str, _UnboundMessage],
        echoes: list[Any], begun: object,
    ) -> str | None:
        # Callbacks author the slots and their bytes. Only the canonical
        # journal (or an exact model request in a result) supplies the root.
        observed = {
            row["id"]: (row, message.raw)
            for message in deferred.values() for row in message.rows
            if row["id"] in app.reserved_positions
        }
        try:
            canonical = await asyncio.to_thread(self.history.observed_slots, tuple(observed))
        except _INIT_JOURNAL_ERRORS:
            canonical = []
            self.session.review_view.note_gap("provider_projection_unverified")
        located: list[tuple[dict[str, Any], Literal["native", "live"], bytes | None]] = []
        for row in canonical:
            callback, raw = observed[row["id"]]
            if (
                row["source"]["itemKind"] == callback["source"]["itemKind"]
                and row["step"]["id"] == callback["step"]["id"]
                and row["visibleText"] == callback["visibleText"]
            ):
                located.append((row, "native", raw))
        owner = self.pending.get(echoes[0]) if len(echoes) == 1 and isinstance(echoes[0], str) else None
        if owner is not None and owner.bound and isinstance(begun, list):
            # A result names its exact model requests. With one known user root,
            # this links a still-unflushed callback without using its answer text.
            already_located = {row["id"] for row in canonical}
            for item, message in deferred.items():
                if not message.model_id or message.model_id not in begun or item in self.history.removed:
                    continue
                for row in message.rows:
                    if row["id"] not in already_located:
                        row["source"]["turn"] = owner.id
                        located.append((row, "live", message.raw))
        retained = {}
        for row, origin, raw in located:
            if row["id"] in app.reserved_positions:
                if isinstance(row, _reply_figures.ReplyMarkdown):
                    row.completed_here = True
                self.session.review_view.observe(row, retain=True, history_origin=origin, raw=raw, item_complete=True)
                if row["id"] not in app.reserved_positions:
                    retained[row["id"]] = row
        projected = None
        projected_root = echoes[0] if len(echoes) == 1 else None
        if len(echoes) > 1 and all(isinstance(item, str) for item in echoes):
            # Multiple echoes can suppress only the pane copy of a canonical reply.
            # Every additional input must already have been admitted to the same root.
            inputs = set(echoes)
            canonical_roots = {row["source"]["turn"] for row, origin, _ in located if origin == "native"}
            confirmed = [
                turn for turn in inputs & canonical_roots
                if (root := self.pending.get(turn)) is not None and root.bound and inputs - {turn} <= root.steered
            ]
            if len(confirmed) == 1:
                projected_root = confirmed[0]
        if projected_root and isinstance(begun, list) and begun and isinstance(begun[-1], str):
            finals = [
                replies for message in deferred.values() if message.model_id == begun[-1]
                and (replies := [row for row in message.rows if row.get("role") == "reply"])
            ]
            if len(finals) == 1:
                parts = [retained.get(row["id"]) for row in finals[0]]
                if all(part and part["source"]["turn"] == projected_root for part in parts):
                    projected = "\n".join(part["visibleText"] for part in parts if part)
        # A native rewind definitively retires its observed slots.
        for slot in tuple(app.reserved_positions):
            if slot.rsplit("/", 1)[0] in self.history.removed:
                del app.reserved_positions[slot]
        remaining = {slot.rsplit("/", 1)[0] for slot in app.reserved_positions}
        for item in deferred.keys() - remaining:
            del deferred[item]
        return projected

    async def _observe_goal_result(self, message: dict[str, Any], error_item: str) -> None:
        failed = message.get("is_error") is True and message.get("terminal_reason") == "api_error"
        self.goal, warning = await asyncio.to_thread(
            self.history.goal_after_turn, error_item if failed else ""
        )
        if warning:
            self.session.review_view.observe(warning, retain=True, rendered=True)
        if not self.goal or self.goal["state"] != "active":
            self.deferred_goal = self.failed_goal_turn = None
            return
        # Slash-command responses do not change the outcome of the last model turn.
        if not failed and not (type(turns := message.get("num_turns")) is int and turns > 0):
            return
        self.failed_goal_turn = self.goal["id"] if failed else None
        self.deferred_goal = None
        if message.get("terminal_reason") == "completed":
            # Claude skips its evaluator while a background shell or subagent is running.
            if running := self.tasks.goal_deferring_tasks():
                self.deferred_goal = self.goal["id"], running

    def _observe_attention(self, message: dict[str, Any]) -> None:
        if message.get("type")=="result" and not message.get("parent_tool_use_id"):
            models=message.get("modelUsage")
            if isinstance(models,dict):
                model=models.get(self.model)
                if isinstance(model,dict) and type(model.get("contextWindow")) is int and model["contextWindow"]>0:
                    self.portable_window=model["contextWindow"]
            usage=message.get("main_turn_usage")
            if isinstance(usage,dict) and type(usage.get("input_tokens")) is int:
                self.portable_used=sum(value for key in ("input_tokens","cache_creation_input_tokens","cache_read_input_tokens","output_tokens")
                                       if type(value:=usage.get(key)) is int and value>=0)
        if message.get("isReplay"):
            return
        if message.get("parent_tool_use_id"):
            return
        if self.root and self.limit_root != self.root.id:
            self.limit_root = self.root.id
            self.rejected_limits.clear()
            if self.attention and self.attention["kind"] == "usage_limit":
                self.attention = None
        match message.get("type"):
            case "rate_limit_event":
                info = message.get("rate_limit_info")
                if not isinstance(info, dict):
                    return
                allowed = ("allowed", "allowed_warning")
                status = info.get("status")
                permitted = (
                    info.get("overageStatus") in allowed
                    or info.get("isUsingOverage") is True
                    or info.get("overageInUse") is True
                )
                window = info.get("rateLimitType") or "unknown"
                if not isinstance(window, str):
                    return
                if status == "rejected" and not permitted:
                    reset = info.get("resetsAt")
                    self.rejected_limits[window] = (
                        reset if type(reset) is int and 0 < reset < 253402300800 else None
                    )
                elif status in allowed or permitted:
                    self.rejected_limits.pop(window, None)
                else:
                    return
                if self.rejected_limits:
                    self.attention = {"kind": "usage_limit", "reason": "rate_limited"}
                    dates = [date for date in self.rejected_limits.values() if date is not None]
                    if len(dates) == len(self.rejected_limits):
                        self.attention["resets_at"] = max(dates)
                elif self.attention and self.attention["kind"] == "usage_limit":
                    self.attention = None
            case "assistant":
                error = message.get("error")
                if error == "rate_limit" and not (
                    self.attention and self.attention["kind"] == "usage_limit"
                ):
                    self.attention = {"kind": "usage_limit", "reason": "rate_limited"}
            case "result":
                if message.get("terminal_reason") in ("aborted_tools", "aborted_streaming"):
                    return
                if message.get("is_error") is not True and message.get("subtype") == "success":
                    self.attention = None
                    self.rejected_limits.clear()
                elif message.get("api_error_status") == 401:
                    self.attention = {"kind": "sign_in", "reason": "credential_rejected"}
                elif message.get("api_error_status") == 403:
                    self.attention = {"kind": "work_failure", "reason": "permission_denied"}
                elif message.get("api_error_status") == 429:
                    if not self.attention or self.attention["kind"] != "usage_limit":
                        self.attention = {"kind": "usage_limit", "reason": "rate_limited"}
                    if deadline := _gateway_cooldown(message.get("result")):
                        dates = [
                            t
                            for key, t in self.rejected_limits.items()
                            if key != "unknown" or t is not None
                        ]
                        if all(t is not None for t in dates):
                            self.attention["resets_at"] = max(deadline, *[t for t in dates if t is not None]) if dates else deadline
                elif not self.attention or self.attention["kind"] == "work_failure":
                    self.attention = {"kind": "work_failure", "reason": "provider_failed"}

    def _ledger_child(self, row: dict, work: str) -> None:
        if work:
            row["workId"] = work
            if child := self.tasks.child_for_work(work):
                row["source"]["ledgerChild"] = child

    def _show_output(self, text: str, work_id: str = "", *, state: State = "done") -> None:
        item = "notice:" + str(uuid4())
        turn = work_id or (self.root.id if self.root else item)
        row = activity(
            "claude",
            self.thread_id,
            turn,
            item,
            "worker_notice",
            "sys",
            text.partition("\n")[0],
            text=text,
            state=state,
            observed=True,
            app_only=True,
        )
        self._ledger_child(row, work_id)
        self.session.review_view.observe(row, retain=True, rendered=True)

    def _end_hooks(self, scope: str = "") -> None:
        for key, row in tuple(self.hook_rows.items()):
            if scope and key[0] != scope:
                continue
            del self.hook_rows[key]
            self.session.review_view.observe(
                {**row, "step": {**row["step"], "state": "unknown"}}, retain=True, rendered=True,
            )

    def _open_request_row(
        self, request: str, turn: str, work: str, kind: str, heading: str,
        raw: bytes | None, interactive: bool = True,
    ) -> None:
        item = "request:" + request
        row = activity(
            "claude",
            self.thread_id,
            work or turn or item,
            item,
            kind + "_request",
            "call",
            heading,
            state="running",
            observed=True,
            app_only=True,
        )
        if interactive:
            row["step"]["requestId"] = request
        self._ledger_child(row, work)
        self.request_rows[request] = _RequestRow(row, kind, "author" if interactive else "harness")
        self.session.review_view.observe(row, retain=True, rendered=True, raw=raw)

    def _settle_request_row(self, request: str, behavior: str, choice: str = "") -> None:
        entry = self.request_rows.pop(request, None)
        if entry is None:
            return
        row = entry.row
        step = {k: v for k, v in row["step"].items() if k != "requestId"}
        step["state"] = (
            "done" if behavior == "allow" else "declined" if behavior == "deny" else "unknown"
        )
        view = self.session.review_view
        view.observe({**row, "step": step}, retain=True, rendered=True)
        if not behavior:
            return
        verb = "answer" if entry.kind == "question" else "allow" if behavior == "allow" else "deny"
        decision = activity(
            "claude",
            self.thread_id,
            row["source"]["turn"],
            row["id"] + "/decision",
            "request_decision",
            verb,
            step["object"],
            text=choice or entry.choice,
            observed=True,
            app_only=True,
        )
        decision["step"]["actor"] = {"kind": entry.decision_actor}
        self._ledger_child(decision, row.get("workId", ""))
        view.observe(decision, retain=True, rendered=True)

    async def command_response(
        self, name: str, argument: str, operation: str, timeout: float = _STEER_CUSTODY_SECONDS,
        *, input_id: str | None = None,
    ) -> dict[str, Any]:
        """Wait for the journal entry attached to this exact native input."""
        action = input_id or str(uuid4())
        await self._send(
            action, "/" + name + (" " + argument if argument else ""), "later", operation=operation
        )
        diagnostic = SESSION_DIAGNOSTICS.get(operation)
        try:
            async with asyncio.timeout(timeout):
                while self.connected:
                    self.goal, entry = await asyncio.to_thread(
                        self.history.command_state, action, diagnostic=diagnostic
                    )
                    if entry:
                        return entry
                    changed = self.changed
                    try:
                        async with asyncio.timeout(0.15):
                            await changed.wait()
                    except TimeoutError:
                        pass
        except (TimeoutError, asyncio.CancelledError):
            self.connected = False
            raise
        raise ProtocolDefect("Claude did not confirm the command")

    async def command_report(self, name: str, argument: str, operation: str) -> tuple[str, str]:
        entry = await self.command_response(name, argument, operation)
        run = entry.get("commandRun") or {}
        output, identifier = entry.get("content"), entry["uuid"]
        if (
            run.get("command") != name
            or run.get("args") != argument
            or not isinstance(output, str)
            or not output.startswith("<local-command-stdout>")
            or not output.endswith("</local-command-stdout>")
        ):
            raise ProtocolDefect("Claude did not provide the requested local command report")
        turn = await asyncio.to_thread(self.history.turn_for_item, identifier)
        if not turn:
            raise ProtocolDefect("Claude did not identify the report's conversation position")
        row = command_block(self.thread_id, turn, identifier, output)
        self.session.review_view.observe(row, retain=True, rendered=True)
        return identifier, row["visibleText"]

    async def mcp_app_request(self, source: dict, method: str, params: dict) -> dict:
        return await _claude_mcp_apps.request(self, source, method, params)

    def _retain_partial(self, stream: ClaudeStream, *, include_reply: bool = True) -> str:
        for row, raw in stream.incomplete(include_reply=include_reply):
            self.session.review_view.observe(row, retain=True, rendered=True, raw=raw)
        return stream.row["visibleText"] if include_reply else ""

    def _coalesce_model_usage(self, scope: tuple[str, str], native: dict[str, Any]) -> None:
        for windows in (self.streams, self.displaced_streams):
            if (stream := windows.get(scope)) and stream.model_id == native.get("id"):
                stream.coalesce_usage(native)
                if not stream.pending:
                    del windows[scope]
                return

    async def _display(
        self, message: dict[str, Any], echoes: list[str], owner: str, projected_final: str | None = None
    ) -> None:
        kind, item = message.get("type"), message.get("uuid")
        raw = getattr(message, "raw", None)
        stamp = message.get("timestamp")
        agent = message.get("agent_id")
        child = agent if owner and isinstance(agent, str) and self.tasks.agent_owners.get(agent) == owner else None
        if child:
            turn = child
            if item:
                item = f"agent:{child}/{item}"
        else:
            turn = (echoes[0] if echoes else "") or message.get("run_id") or owner
        scope = owner or "main"
        view = getattr(self.session, "review_view", None)
        parent = message.get("parent_tool_use_id")
        stream_scope = (agent if isinstance(agent, str) else "", parent if isinstance(parent, str) else "")
        stream = self.streams.get(stream_scope)
        if kind == "stream_event":
            if message.get("isReplay") or _private_assistant(message):
                return
            if owner and not agent:
                child = self.tasks.child_for_work(owner)
            match message.get("event"):
                case {"type": "message_start", "message": {"id": str(model_id)}} if item and model_id:
                    if any(stream_scope) and not child:
                        if view:
                            view.note_gap("provider_projection_unverified")
                        return
                    earlier = self.displaced_streams.get(stream_scope)
                    repeated = any(previous and previous.model_id == model_id for previous in (stream, earlier))
                    if stream and stream.pending:
                        if earlier:
                            self._retain_partial(earlier)
                            if view:
                                view.note_gap("retained_order_unverified")
                        self.displaced_streams[stream_scope] = stream
                    if repeated:
                        self.streams.pop(stream_scope, None)
                        if view:
                            view.note_gap("provider_projection_unverified")
                        return
                    row = review_block(
                        "claude",
                        self.thread_id,
                        child or turn or item,
                        f"live:{item}",
                        "assistant",
                        None,
                        "",
                    )
                    self._ledger_child(row, owner)
                    if child:
                        row["source"]["ledgerChild"] = child
                    typed_row(row, "reply", {"state": "running"}, actor="child" if owner else "agent",
                              timestamp=stamp, observed=True)
                    self.streams[stream_scope] = ClaudeStream(row, model_id, WINDOW_BYTES)
                case {"type": "content_block_start" | "content_block_delta" | "message_delta"} as event if stream:
                    if not stream.observe(event, raw, stamp) and view:
                        view.note_gap("retention_limit")
                case {"type": str(name)} if view and name and name not in (
                    "message_start", "message_delta", "message_stop",
                    "content_block_start", "content_block_delta", "content_block_stop",
                ):
                    if any(stream_scope) and not child:
                        view.note_gap("provider_projection_unverified")
                        return
                    ident = view.observation_id("unknown_stream_event")
                    row = activity("claude", self.thread_id, child or turn or ident, ident, "unknown_stream_event",
                                   "other", f"unknown stream event · {name}", timestamp=stamp, observed=True, app_only=True)
                    if child:
                        row["workId"] = owner
                        row["source"]["ledgerChild"] = child
                        row["step"]["actor"] = {"kind": "child"}
                    view.observe(row, retain=True, rendered=True, raw=raw)
            return
        if kind == "assistant":
            native = message.get("message") or {}
            private = _private_assistant(message)
            if not message.get("isReplay"):
                for windows in (self.streams, self.displaced_streams):
                    matched = windows.get(stream_scope)
                    if matched and matched.model_id == native.get("id"):
                        if not private:
                            matched.coalesce(native.get("content"))
                        if private or not matched.pending:
                            del windows[stream_scope]
                        break
            if private:
                return  # The diagnostic action projects this private output separately.
        if not item:
            if kind in ("assistant", "user"):
                if view is not None:
                    name = "unaddressed_" + kind
                    ident = view.observation_id(name)
                    row = activity("claude", self.thread_id, turn or ident, ident, name,
                                   "other", f"{kind} without a native id",
                                   text=tool_content((message.get("message") or {}).get("content")),
                                   timestamp=stamp, observed=True, app_only=True)
                    self._ledger_child(row, owner)
                    view.observe(row, retain=True, rendered=True, raw=raw)
                    if kind == "assistant" and raw is not None and not message.get("isReplay"):
                        self._coalesce_model_usage(stream_scope, native)
                return
            item = "event:" + hashlib.sha256(raw or json.dumps(message, sort_keys=True).encode()).hexdigest()
        if kind in ("assistant", "user"):
            content = message.get("message", {}).get("content", [])
            # A replayed user row is canonical only after history establishes its receiving turn.
            if not turn:
                if not owner:
                    return
            if kind == "assistant":
                self.sent_calls.update(tool_call_ids(content, CLAUDE_SENT_MESSAGE))
            await _claude_mcp_apps.observe(self, message, turn, item, content)
            texts = []
            rows = content_blocks(
                self.thread_id,
                turn,
                item,
                kind,
                content,
                tool_result=message.get("tool_use_result"),
                sent_calls=self.sent_calls,
                write_calls={
                    call for (source, call), (name, _) in self.figure_calls.items()
                    if source == scope and name == "Write"
                } if kind == "user" else (),
                timestamp=stamp,
                observed=True,
            )
            for row in rows:
                if owner:
                    self._ledger_child(row, owner)
                    row["step"]["actor"] = {"kind": "child"}
                item_kind = row["source"]["itemKind"]
                if kind == "assistant" and item_kind in ("tool_use", "server_tool_use") and isinstance(content, list):
                    part = content[int(row["id"].rsplit("/", 1)[1])]
                    if isinstance(call := part.get("id"), str) and isinstance(name := part.get("name"), str):
                        self.figure_calls[scope, call] = name, row
                if (item_kind == "tool_result" or item_kind.endswith("_tool_result")) and view:
                    call = row["step"]["id"]
                    pending = self.figure_calls.get((scope, call))
                    if pending and pending[1]["source"]["turn"] == turn:
                        name, original = pending
                        self.figure_calls.pop((scope, call))
                        result = row["step"]
                        result["verb"] = original["step"]["verb"]
                        step = {**original["step"], "state": result["state"]}
                        step.update({key: result[key] for key in ("exit", "took", "count") if key in result})
                        start, end = step.get("at", {}), result.get("at", {})
                        if "took" not in step and start.get("source") == end.get("source") and "value" in start and "value" in end:
                            duration = datetime.fromisoformat(end["value"]) - datetime.fromisoformat(start["value"])
                            if duration.total_seconds() >= 0:
                                step["took"] = {"millis": int(duration.total_seconds() * 1000), "source": start["source"]}
                        finished = {**original, "step": step}
                        outputs = tool_outputs(content, message.get("tool_use_result"))
                        if call in outputs:
                            finished = tool_figure(finished, name, call, outputs[call]) or finished
                        view.observe(finished, retain=True, rendered=True)
                rendered = item_kind != "user" and not message.get("isReplay")
                if isinstance(row, _reply_figures.ReplyMarkdown) and row.files:
                    row.completed_here = rendered and not (owner or agent or message.get("parent_tool_use_id"))
                if rendered and item_kind == "assistant":
                    texts.append(row["visibleText"])
                if view:
                    view.observe(row, retain=True, rendered=rendered, raw=raw,
                                 item_complete=True if rendered and item_kind == "assistant" else None)
            if kind == "assistant" and rows and view and raw is not None and not message.get("isReplay"):
                self._coalesce_model_usage(stream_scope, native)
            if kind == "user" and isinstance(content, list):
                self.sent_calls.difference_update(
                    p["tool_use_id"] for p in content if isinstance(p, dict) and "tool_use_id" in p
                )
            if texts:
                self.last_assistant[scope] = "\n".join(texts)
            return
        if kind == "result":
            if message.get("isReplay"):
                return
            for key, (_, started) in tuple(self.figure_calls.items()):
                if key[0] == scope:
                    del self.figure_calls[key]
                    step = {**started["step"], "state": "unknown"}
                    if view:
                        view.observe({**started, "step": step}, retain=True, rendered=True)
            work_id = owner or turn or ""
            self.mcp_app_calls = {call: pending for call, pending in self.mcp_app_calls.items() if pending[0] != turn}
            self._end_hooks(scope)
            index = message.get("result_index")
            if type(index) is int and not owner:
                if self.result_index is not None and index > self.result_index + 1 and view:
                    view.note_gap("provider_projection_unverified")
                    self._show_output(
                        f"claude omitted {index - self.result_index - 1} result(s)", owner, state="failed"
                    )
                self.result_index = index
            private_output = message.get("local_command") == "heapdump"
            answer = None if private_output else message.get("result")
            previous = self.last_assistant.pop(scope, None)
            unexpected = answer if isinstance(answer, str) and answer not in (previous, projected_final) else ""
            visible_answer = visible_text(unexpected)
            reason = message.get("terminal_reason")
            subtype = message.get("subtype")
            failed = bool(reason and reason != "completed" or message.get("is_error") or subtype != "success")
            begun = message.get("begun_message_ids")
            claimed = message.get("user_message_uuids")
            if not isinstance(claimed, list):
                claimed = [message.get("user_message_uuid")]
            for windows in (self.displaced_streams, self.streams):
                for key, observed in tuple(windows.items()):
                    root = observed.row["source"]["turn"]
                    addressed = key == stream_scope and (
                        root in claimed or root == message.get("run_id") or root == agent
                    )
                    if not addressed and not (isinstance(begun, list) and observed.model_id in begun):
                        continue
                    del windows[key]
                    if not private_output:
                        current = windows is self.streams and key == stream_scope
                        covered_reply = current and not failed and visible_answer.startswith(observed.row["visibleText"])
                        partial = self._retain_partial(observed, include_reply=not covered_reply)
                        if current and visible_answer == partial:
                            unexpected = ""
            if not private_output and failed:
                details = [str(reason or subtype or "provider stopped")]
                if type(status := message.get("api_error_status")) is int:
                    details.append(f"http {status}")
                for value in [
                    message.get("startup_failure_reason"),
                    *(message.get("errors") or []),
                ]:
                    if (
                        isinstance(value, str)
                        and value
                        and value != answer
                        and value not in details
                    ):
                        details.append(value)
                summary = " · ".join(details)
            else:
                summary = "turn usage"
            # Streaming result usage covers the main turn. The per-model breakdown
            # and estimated cost are running totals and include child agents.
            shown = {
                label: message[key]
                for key, label in (
                    ("usage", "main_turn_usage"),
                    ("modelUsage", "cumulative_model_usage"),
                    ("total_cost_usd", "cumulative_estimated_cost_usd"),
                    ("duration_ms", "duration_ms"),
                    ("duration_api_ms", "duration_api_ms"),
                    ("num_turns", "num_turns"),
                )
                if message.get(key) is not None
            }
            if not private_output and view and isinstance(item, str):
                usage = shown.get("main_turn_usage")
                incoming = usage.get("input_tokens") if isinstance(usage, dict) else None
                outgoing = usage.get("output_tokens") if isinstance(usage, dict) else None
                if not failed and type(incoming) is int and type(outgoing) is int:
                    summary = f"tokens · {incoming:,} in · {outgoing:,} out"
                row = activity("claude", self.thread_id, turn or work_id or item, item + "/usage", "usage",
                               "sys", summary, text=unexpected, state="failed" if failed else "done",
                               timestamp=stamp, observed=True, app_only=True)
                if type(duration := shown.get("duration_ms")) is int and duration >= 0:
                    row["step"]["took"] = {"millis": duration, "source": "provider"}
                if not owner and turn:
                    usage = {key: count for key, count in (("input", incoming), ("output", outgoing))
                             if type(count) is int and count >= 0}
                    view.observe_turn(self.thread_id, {"id": turn, **({"usage": usage} if usage else {})})
                self._ledger_child(row, owner)
                view.observe(row, retain=True, rendered=True, raw=raw)
            return
        subtype = message.get("subtype")
        if not view or message.get("isReplay"):
            return
        status = (message.get("patch") or {}).get("status") or message.get("status")
        description = message.get("summary") or message.get("description")
        if subtype == "compact_boundary":
            row = compaction_block(self.thread_id, item)
            typed_row(row, "step", {"verb": "sys", "object": "conversation compacted"}, actor="harness",
                      timestamp=stamp, observed=True)
            view.observe(row, retain=True, rendered=True, raw=raw)
            return
        elif subtype in ("hook_started", "hook_progress", "hook_response"):
            stdout, stderr = message.get("stdout"), message.get("stderr")
            output = message.get("output")
            stdout_or_output = stdout or output
            if isinstance(stdout_or_output, str) and stdout_or_output.lstrip().startswith("{"):
                # Native structured hook stdout can include model-only context.
                try:
                    payload = json.loads(stdout_or_output)
                except ValueError:
                    payload = None
                output = "\n".join(
                    part
                    for part in (
                        payload.get("systemMessage") if isinstance(payload, dict) else None,
                        stderr,
                    )
                    if isinstance(part, str) and part
                )
            elif not isinstance(output, str) or not output:
                output = "\n".join(
                    value for value in (stdout, stderr) if isinstance(value, str) and value
                )
            description = "\n".join(
                value
                for value in (
                    message.get("hook_name"),
                    message.get("hook_event"),
                    message.get("outcome"),
                    output,
                )
                if isinstance(value, str) and value
            )
        if not description and status:
            description = str(status)
        name = str(subtype or kind or "unknown record")
        hook = message.get("hook_id") if subtype in ("hook_started", "hook_progress", "hook_response") else None
        if not isinstance(hook, str) or not hook:
            hook = ""
        previous = self.hook_rows.get((scope, hook)) if hook else None
        if hook:
            item = "hook:" + hook
            name = "hook"
        running = bool(hook) and subtype != "hook_response"
        state = "failed" if message.get("is_error") or message.get("outcome") == "error" else "running" if running else "done"
        row = activity("claude", self.thread_id, (previous or {}).get("source", {}).get("turn") or turn or item,
                       item, name,
                       "sys" if kind in ("system", "command_lifecycle", "prompt_suggestion", "rate_limit_event") else "other",
                       str(message.get("hook_name") or name.replace("_", " ")), text=description if isinstance(description, str) else "",
                       state=state, timestamp=stamp, observed=True, app_only=bool(hook) or item.startswith("event:"))
        self._ledger_child(row, owner)
        if previous and (at := previous["step"].get("at")):
            row["step"]["at"] = at
        if running:
            self.hook_rows[scope, hook] = row
        elif hook:
            self.hook_rows.pop((scope, hook), None)
        view.observe(row, retain=True, rendered=True, raw=raw)
        for child in message.get("workflow_progress", []):
            if child.get("type") != "workflow_agent" or type(child.get("index")) is not int:
                continue
            if type(attempt := child.get("attempt")) is not int:
                continue
            child_id = workflow_member_id(owner, child["index"], attempt)
            parts = [
                f"{label}: {child[key]}"
                for label, key in (
                    ("prompt preview", "promptPreview"),
                    ("result preview", "resultPreview"),
                    ("error", "error"),
                )
                if child.get(key)
            ]
            if not parts:
                continue
            row = activity("claude", self.thread_id, child_id,
                           f"{workflow_member_id(owner, child['index'])}/attempt/{attempt}",
                           "status", "ask", "workflow member", text="\n".join(parts), observed=True, app_only=True)
            self._ledger_child(row, child_id)
            view.observe(row, retain=True)

    def _for_root(
        self, root: _Root, message: dict[str, Any], automatic: bool = False
    ) -> Outcome | None:
        if (
            message.get("session_id") != self.thread_id
            or message.get("parent_tool_use_id")
            or message.get("agent_id")
        ):
            return None
        echoes = message.get("user_message_uuids") or [message.get("user_message_uuid")]
        if not automatic and (
            not isinstance(echoes, list) or not set(echoes).intersection({root.id, *root.steered})
        ):
            return None
        kind = message.get("type")
        if kind == "assistant":
            text = [
                p["text"]
                for p in message.get("message", {}).get("content", [])
                if p.get("type") == "text"
            ]
            if text:
                root.partial = "\n".join(text)
        if kind != "result":
            return None
        reason = message.get("terminal_reason") or ""
        if reason in ("aborted_streaming", "aborted_tools"):
            return Outcome("interrupted", reason, root.partial)
        if message.get("is_error") is True or message.get("subtype") != "success":
            status = message.get("api_error_status")
            observed = (
                {401: "credential_rejected", 403: "permission_denied", 429: "rate_limited"}.get(status)
                if type(status) is int else None
            )
            if (
                observed is None
                and status is None
                and self.attention
                and self.attention["kind"] == "usage_limit"
                and self.limit_root == root.id
                and reason in ("", "api_error", "blocking_limit")
            ):
                observed = "rate_limited"
            category = message.get("subtype") if message.get("subtype") != "success" else None
            return Outcome("failed", observed or reason or category or "provider_failed", root.partial)
        if root.init is not None:
            root.init.completed = True
            if not root.steered and self.steering is None:
                root.init.observe_denials(message.get("permission_denials"))
        answer = message.get("result")
        return Outcome("answered", answer=answer if isinstance(answer, str) else "")


def _gateway_cooldown(result: object) -> int | None:
    """A typed Claude 429 can carry the selected gateway's cooldown in its error text."""
    if not isinstance(result, str) or not result.startswith("API Error:"):
        return None
    interval = r"\(reset after (?:(\d{1,9})h ?)?(?:(\d{1,9})m ?)?(?:(\d{1,9})s)?\)"
    if result.startswith("API Error: Request rejected (429) · All credentials for model "):
        # A nested provider error may have its own deadline. Only use the gateway's outer one.
        match = re.fullmatch(
            r"API Error: Request rejected \(429\) · All credentials for model [^\s()]+ are cooling down (?:\(last error: [\s\S]*\) )?"
            + interval,
            result,
        )
    else:
        match = re.search(interval, result)
    if not match:
        return None
    seconds = sum(
        int(value or 0) * unit for value, unit in zip(match.groups(), (3600, 60, 1), strict=True)
    )
    reset = ceil(time() + seconds)
    return reset if seconds > 0 and reset < 253402300800 else None


async def _ask(
    session: SessionInteraction,
    parameters: dict[str, Any],
    work_id: str,
    request_id: str | None,
    operation: str,
    file_source: tuple[str, str] | None,
) -> dict[str, Any]:
    answers: dict[str, str] = {}
    for question in parameters["questions"]:
        prompt = question["question"]
        options = "\n".join(
            f"{option['label']} · {option['description']}" for option in question["options"]
        )
        multiple = question.get("multiSelect") is True

        answer, _ = await session.ask(
            "question",
            f"{prompt}\n{options}",
            "type choices separated by commas, or your own answer."
            if multiple
            else "type a choice or your own answer.",
            lambda value: bool(value.strip()),
            work_id=work_id,
            operation=operation,
            request_id=request_id or "",
            choices=[option["label"] for option in question["options"]],
            allows_text=True,
            file_source=file_source,
        )
        answers[prompt] = answer
    return {**parameters, "answers": answers}
