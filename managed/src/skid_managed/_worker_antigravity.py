"""Own one stock Antigravity ACP session and project it into Skid's worker."""

from __future__ import annotations

import asyncio
import base64
import hashlib
import json
import os
import re
from collections.abc import AsyncIterator, Callable
from contextlib import asynccontextmanager
from dataclasses import dataclass, field
from pathlib import Path
from tempfile import TemporaryDirectory
from typing import Any, Literal

from ._acp import AcpConnection, AcpRequest, AcpResponseError
from ._antigravity_history import begin_prompt, prompt_outcome
from ._input_attachments import ANTIGRAVITY_IMAGE, ComposedInput, Input, require_input
from ._limits import _MAX_FINAL_TEXT_BYTES
from ._process import ManagedProcess, ProcessLimits
from ._review_items import block
from ._session_interaction import SessionInteraction
from .errors import LaunchRefused, ProtocolDefect, UnsupportedCapability
from .worker import Outcome

MANAGED_SETTINGS_DIRECTORY = "skid-managed"
_IMAGE_FRAME_LIMIT = 16 << 20
type ToolPermission = Literal["strict", "request-review"]


def _object(value: object) -> dict[str, Any]:
    return value if isinstance(value, dict) else {}


def _check_policy(settings_path: Path, cwd: Path | None, grant: str) -> ToolPermission:
    try:
        settings = json.loads(settings_path.read_bytes())
    except FileNotFoundError:
        raise LaunchRefused("settings_missing") from None
    except (OSError, ValueError):
        raise LaunchRefused("subscriber_funding_unverified") from None
    if (
        not isinstance(settings, dict)
        or settings.get("useG1Credits") is not False
        or _object(settings.get("auth")).get("type") != "oauth-personal"
        or settings.get("modelProvider") not in (None, "", False)
        or any(settings.get(key) is not None for key in (
            "gcp", "customModelsConfig", "sandboxProxy", "permissions",
        ))
        or settings.get("allowNonWorkspaceAccess") is True
    ):
        raise LaunchRefused("subscriber_funding_unverified")
    trusted = settings.get("trustedWorkspaces")
    permission = settings.get("toolPermission")
    if (
        grant != "interactive-profile"
        or settings.get("enableTerminalSandbox") is not True
        or permission not in ("strict", "request-review")
        or not isinstance(trusted, list)
        or any(not isinstance(path, str) or not os.path.isabs(path) or os.path.normpath(path) != path
               for path in trusted)
    ):
        raise LaunchRefused("unsupported_grant")
    if cwd is not None and str(cwd.resolve(strict=True)) not in trusted:
        raise LaunchRefused("workspace_untrusted")
    return permission


def check_interactive_settings(home: Path, cwd: Path | None) -> None:
    settings = home / ".gemini/antigravity-cli" / MANAGED_SETTINGS_DIRECTORY / "settings.json"
    _check_policy(settings, cwd, "interactive-profile")


@dataclass
class _Prompt:
    idle: asyncio.Future[dict[str, Any]] | None
    wire: str = ""
    item: str = ""
    text: str = ""
    size: int = 0
    next_segment: bool = False
    stream_closed: bool = False
    tools: set[str] = field(default_factory=set)
    seen_tools: set[str] = field(default_factory=set)
    plan_tools: set[str] = field(default_factory=set)


class AntigravityWorker:
    """Keep the native visit and its pending decisions independent of any viewer."""

    attachment_provider = "Antigravity"
    attention = None
    can_steer = False
    blocking_question = False
    prompt_suggestion = None
    session_title = None
    root_id = None  # ACP does not supply a parent prompt for asynchronous permissions.

    def __init__(
        self, acp: AcpConnection, session: SessionInteraction, cwd: Path, home: Path, settings: Path,
        grant: str, permission: ToolPermission,
    ) -> None:
        self._acp = acp
        self.session = session
        self._cwd = cwd
        self._home = home
        self._settings = settings
        self._grant = grant
        self._permission = permission
        self.review_workspace = str(cwd)
        self.thread_id = ""
        self.model = ""
        self.effort = ""
        self._version_two = False
        self._session_close = False
        self._image_input = False
        self._ready = False
        self._config: list[dict[str, Any]] = []
        self._startup_config: tuple[str, object] | None = None
        self._config_revision = 0
        self._segment = 0
        self._prompt: _Prompt | None = None
        self._last_result: tuple[str, str, Outcome] | None = None
        self.permits: Callable[[str], bool] = lambda _operation: False

    @property
    def connected(self) -> bool:
        return self._ready and not self._acp.closed.is_set()

    def busy(self) -> bool:
        return self._prompt is not None or self._acp.has_pending_requests

    def input_blocked(self) -> bool:
        return not self.connected

    @property
    def attachment_types(self) -> tuple[str, ...]:
        return (ANTIGRAVITY_IMAGE,) if self._image_input else ()

    def qualification_settings(self) -> dict[str, object]:
        return {
            "model": self.model,
            "effort": self.effort,
            "model_provider": "oauth-personal",
            "sandbox": "terminal",
            "approval_policy": self._permission,
            "image_input": self._image_input,
            "session_close": self._session_close,
        }

    async def capture_settings(self) -> dict[str, object]:
        return self.qualification_settings()

    def delegation_modes(self) -> None:
        return None

    def commands_catalog(self) -> list[dict[str, str]]:
        return []

    def available_actions(self) -> list[dict[str, Any]]:
        return []

    def work(self) -> list[dict[str, Any]]:
        return []

    def live_blocks(self) -> list[dict[str, Any]]:
        return []

    def validate_input(self, prompt: Input, operation: str, /) -> None:
        if operation not in ("send", "start") or not self.permits("send"):
            raise UnsupportedCapability("Direct Antigravity input is unavailable")
        if isinstance(prompt, ComposedInput):
            if prompt.has_files or prompt.additional_context:
                raise UnsupportedCapability("Antigravity file and resource delivery is unqualified")
            # Bound the ACP envelope, escaped text and base64 image parts before writing.
            encoded = len(json.dumps(prompt.text).encode()) + 256
            for attachment in prompt.attachments:
                if (
                    attachment.kind != "image"
                    or attachment.media_type not in self.attachment_types
                    or not attachment.data
                ):
                    raise UnsupportedCapability("Antigravity attachment delivery is unqualified")
                encoded += 64 + 4 * ((len(attachment.data) + 2) // 3)
            if prompt.attachments and encoded >= _IMAGE_FRAME_LIMIT:
                raise UnsupportedCapability("Antigravity image input exceeds the transport limit")
            require_input(self.permits, "send", prompt)

    async def page(self, cursor: str, direction: str = "asc", *, work_id: str = "") -> dict[str, Any]:
        # ACP resume returns the same provider conversation without replay. The app
        # journal retains Skid turns. Never report a complete imported native archive.
        return {"blocks": [], "next_cursor": "", "gaps": ["native_history_unavailable"]}

    async def result_for_turn(self, root: str, /) -> Outcome:
        if self._last_result and self._last_result[1] == root:
            return self._last_result[2]
        return Outcome("unknown", "provider_lost")

    async def fork_point(self) -> dict[str, object]:
        return {}

    async def unread_revision(self) -> str:
        return ""

    async def prepare_restart(self) -> None:
        if self.busy():
            raise UnsupportedCapability("The active ACP prompt still owns its connection")

    async def refresh_restart_catalog(self, executable: Path) -> None:
        # An ACP model catalog belongs to an open connection.
        pass

    async def delivery_position(
        self, action: str, expected: ComposedInput | None = None, root_hint: str = "", /
    ) -> tuple[str, str] | None:
        if self._last_result and self._last_result[0] == action:
            root = self._last_result[1]
            return (root, root) if not root_hint or root_hint == root else None
        return None

    async def delivery_status(
        self, action: str, root: str, expected: ComposedInput | None = None, /
    ) -> str | None:
        return "accepted" if await self.delivery_position(action, expected, root) else None

    async def retire_if_idle(self) -> bool:
        if not self.connected or not self._session_close or self.busy():
            return False
        profile = self._home / ".gemini"
        saved = await asyncio.to_thread(begin_prompt, profile, self.thread_id)
        if saved is None or saved.file_id is None or self.busy() or not self.connected:
            return False
        try:
            async with asyncio.timeout(2):
                _, receipt = await self._acp.request("session/close", {"sessionId": self.thread_id})
        except AcpResponseError as error:
            raise ProtocolDefect("Stock did not confirm the exact conversation close") from error
        if receipt or saved != await asyncio.to_thread(begin_prompt, profile, self.thread_id):
            raise ProtocolDefect("The closed conversation archive did not match")
        await self._acp.finish()
        return True

    async def open(self, expected_account: str | None, tier: str | None, model: str | None,
                   effort: str | None, resume: str | None) -> None:
        # T3 sends both initialize shapes. Some stock agents report version 2
        # while still using the v1 fields and authenticate method.
        client = {"name": "skid", "title": "Skid", "version": "1"}
        _, initialized = await self._acp.request("initialize", {
            "protocolVersion": 2, "info": client, "capabilities": {}, "clientInfo": client,
            "clientCapabilities": {
                "fs": {"readTextFile": False, "writeTextFile": False},
                "terminal": False, "session": {"notices": {}, "compaction": {}},
            },
        })
        if type(initialized.get("protocolVersion")) is not int or initialized["protocolVersion"] not in (1, 2):
            raise LaunchRefused("provider_unavailable")
        self._version_two = isinstance(initialized.get("info"), dict)
        if self._version_two:
            capabilities = _object(initialized.get("capabilities"))
            session = _object(capabilities.get("session"))
            resume_supported = capabilities.get("session") is not None
        else:
            capabilities = _object(initialized.get("agentCapabilities"))
            session = _object(capabilities.get("sessionCapabilities"))
            resume_supported = session.get("resume") is not None
            self._image_input = _object(capabilities.get("promptCapabilities")).get("image") is True
        self._session_close = resume_supported and isinstance(session.get("close"), dict)
        if resume and not resume_supported:
            raise LaunchRefused("provider_unavailable")

        auth = "auth/login" if self._version_two else "authenticate"
        credentials = {"methodId": "oauth-personal"}
        async def authenticate() -> None:
            try:
                await self._acp.request(auth, credentials)
            except AcpResponseError as error:
                if error.code == -32000:
                    raise LaunchRefused("sign_in_required") from None
                raise

        await authenticate()
        parameters: dict[str, Any] = {"cwd": str(self._cwd), "mcpServers": []}
        method = "session/new"
        if resume:
            method = "session/resume"
            parameters["sessionId"] = resume
        try:
            _, opened = await self._acp.request(method, parameters)
        except AcpResponseError as error:
            if error.code != -32000:
                raise
            # The agent may require the same authentication again during setup.
            # T3 retries only the pre-prompt setup, using the configured method.
            advertised = initialized.get("authMethods")
            if advertised is not None and not any(
                row.get("methodId" if self._version_two else "id") == "oauth-personal" and row.get("type") in (None, "agent")
                for row in map(_object, advertised if isinstance(advertised, list) else [])
            ):
                raise LaunchRefused("provider_unavailable") from None
            await authenticate()
            try:
                _, opened = await self._acp.request(method, parameters)
            except AcpResponseError as retry_error:
                if retry_error.code == -32000:
                    raise LaunchRefused("sign_in_required") from None
                raise

        native = opened.get("sessionId", resume)
        if not isinstance(native, str) or not re.fullmatch(r"[a-zA-Z0-9_-]+", native):
            raise LaunchRefused("provider_unavailable")
        if resume and native != resume:
            raise LaunchRefused("wrong_conversation")
        metadata = _object(_object(opened.get("_meta")).get("antigravity"))
        if expected_account is not None:
            email = metadata.get("email")
            if not isinstance(email, str) or not email.strip():
                raise LaunchRefused("account_unverified")
            identity = f"Antigravity\0{(self._home / '.gemini').resolve(strict=True)}\0{email.strip().lower()}"
            if hashlib.sha256(identity.encode()).hexdigest() != expected_account:
                raise LaunchRefused("account_unverified")
        effective_tier = _object(metadata.get("tier")).get("id")
        if not isinstance(effective_tier, str) or not effective_tier or (tier is not None and effective_tier != tier):
            raise LaunchRefused("tier_unverified")

        self.thread_id = native
        self._set_config(opened.get("configOptions", []))
        if self._startup_config and self._startup_config[0] == native:
            self._set_config(self._startup_config[1])
        self._startup_config = None
        selections: dict[str, tuple[str, str]] = {}
        for category, expected in (("model", model), ("thought_level", effort)):
            if not expected:
                continue
            option = self._selection(category)
            config_id = option.get("configId" if self._version_two else "id")
            if not isinstance(config_id, str):
                raise LaunchRefused("selection_unavailable")
            selections[category] = config_id, expected
            if option.get("currentValue") == expected:
                continue
            options = option.get("options")
            offered = set()
            for choice in map(_object, options if isinstance(options, list) else []):
                choices = choice.get("options")
                for value in map(_object, choices if isinstance(choices, list) else [choice]):
                    if isinstance(value.get("value"), str):
                        offered.add(value["value"])
            if expected not in offered:
                raise LaunchRefused("selection_unavailable")
            params = {"sessionId": native, "configId": config_id, "value": expected}
            if self._version_two:
                params["type"] = "id"
            revision = self._config_revision
            _, selected = await self._acp.request("session/set_config_option", params)
            if self._config_revision == revision:
                self._set_config(selected.get("configOptions", []))
        if any(
            self._selection(category, config_id).get("currentValue") != expected
            for category, (config_id, expected) in selections.items()
        ):
            raise LaunchRefused("selection_unverified")
        self.model = self._selection("model").get("currentValue") or ""
        self.effort = self._selection("thought_level").get("currentValue") or ""
        self._ready = True

    def _set_config(self, options: object) -> None:
        self._config = [entry for entry in options if isinstance(entry, dict)] if isinstance(options, list) else []
        self._config_revision += 1

    def _selection(self, category: str, config_id: str | None = None) -> dict[str, Any]:
        key = "configId" if self._version_two else "id"
        return next((
            option for option in self._config
            if option.get("category") == category and option.get("type") == "select"
            and (config_id is None or option.get(key) == config_id)
        ), {})

    def on_notification(self, method: str, params: dict[str, Any]) -> None:
        if method != "session/update":
            return
        native, update = params.get("sessionId"), _object(params.get("update"))
        kind = update.get("sessionUpdate")
        if not isinstance(native, str) or _object(params.get("_meta")).get("isReplay") is True:
            return
        if not self.thread_id and kind == "config_option_update":
            self._startup_config = native, update.get("configOptions")
        if native != self.thread_id:
            return
        if kind == "config_option_update":
            self._set_config(update.get("configOptions"))
            return
        turn = self._prompt
        if turn is None or not turn.wire or turn.stream_closed:
            return
        if kind == "state_update" and turn.idle and update.get("state") == "idle":
            turn.stream_closed = True
            turn.idle.set_result(update)
            return
        tool_update = kind == "tool_call_update" or (kind == "tool_call" and not self._version_two)
        compaction = kind in ("compaction_update", "compaction_summary_chunk")
        if tool_update or compaction:
            tool_id = update.get("compactionId" if compaction else "toolCallId")
            if not isinstance(tool_id, str) or not tool_id:
                raise ProtocolDefect("The ACP update has no native tool id")
            if compaction:
                tool_id = f"acp-compaction:{tool_id}"
            status = update.get("status")
            settled = status in ("completed", "failed") or (compaction and status == "cancelled")
            # agy sends checklist updates as a tool call, including followups
            # that contain only its id. T3 projects this native call as a plan.
            if tool_id in turn.plan_tools or (
                update.get("title") == "Run update_steps" and update.get("kind") in (None, "other")
            ):
                if settled:
                    turn.plan_tools.discard(tool_id)
                else:
                    turn.plan_tools.add(tool_id)
                return
            if tool_id not in turn.seen_tools:
                turn.seen_tools.add(tool_id)
                turn.next_segment = True
                turn.tools.add(tool_id)
            if settled:
                turn.tools.discard(tool_id)
            elif compaction or status in ("pending", "in_progress"):
                turn.tools.add(tool_id)
            return
        if kind != "agent_message_chunk":
            return
        content = _object(update.get("content"))
        text = content.get("text")
        if content.get("type") != "text" or not isinstance(text, str):
            raise ProtocolDefect("The ACP assistant chunk is not text")
        if not text:
            return
        turn.size += len(text.encode())
        if turn.size > _MAX_FINAL_TEXT_BYTES:
            raise ProtocolDefect("The ACP answer exceeded the result limit")
        if not turn.item or turn.next_segment:
            turn.next_segment = False
            turn.text = ""
            turn.item = f"assistant:{native}:runtime:{self._acp.visit}:segment:{self._segment}"
            self._segment += 1
        turn.text += text
        self.session.review_view.observe(
            block("antigravity", native, turn.wire, turn.item, "assistant", None, turn.text),
            retain=True, rendered=True,
        )

    async def on_request(self, request: AcpRequest) -> None:
        if request.method != "session/request_permission":
            await request.reject(-32601, "Method not found")
            return
        params = request.params
        tool = _object(params.get("toolCall"))
        subject = _object(params.get("subject"))
        if self._version_two:
            tool = _object(subject.get("toolCall")) or subject
        tool_id = tool.get("toolCallId")
        cancelled = {"outcome": {"outcome": "cancelled"}}
        options: dict[str, str] = {}
        offered = params.get("options")
        for option in map(_object, offered if isinstance(offered, list) else []):
            key, name = option.get("optionId"), option.get("name")
            if (
                option.get("kind") in ("allow_once", "reject_once")
                and isinstance(key, str) and key and isinstance(name, str)
            ):
                if key in options:
                    raise ProtocolDefect("An ACP permission repeats an offered choice")
                options[key] = name
        if (
            not self._ready or request.repeated or params.get("sessionId") != self.thread_id
            or not isinstance(tool_id, str) or not tool_id or tool_id.startswith("interaction_")
            or not options
        ):
            await request.respond(cancelled)
            return
        title = params.get("title") if subject.get("type") == "command" else tool.get("title")
        choices = tuple(options)
        labels = " · ".join(f"{key} ({label})" for key, label in options.items())
        choice, _ = await self.session.ask(
            "approval", title if isinstance(title, str) else "", labels, choices.__contains__,
            operation="request.answer", request_id=request.key, choices=choices,
        )
        try:
            self._check_workspace()
        except (LaunchRefused, OSError):
            await request.respond(cancelled)
            raise ProtocolDefect("Antigravity launch authority changed") from None
        await request.respond({"outcome": {"outcome": "selected", "optionId": choice}})
        self.session.answer_submitted(request.key)

    def _check_workspace(self) -> None:
        if _check_policy(self._settings, self._cwd, self._grant) != self._permission:
            raise LaunchRefused("workspace_policy_changed")

    async def run(self, text: Input, admitted: Callable[[str, str], None], action: str) -> Outcome:
        if self.busy() or not self.connected:
            return Outcome("failed", "busy" if self.busy() else "unavailable")
        self.validate_input(text, "send")
        try:
            self._check_workspace()
        except (LaunchRefused, OSError):
            return Outcome("failed", "provider_refused")
        prompt = [{"type": "text", "text": text.text if isinstance(text, ComposedInput) else text}]
        if isinstance(text, ComposedInput):
            for attachment in text.attachments:
                assert attachment.data is not None
                prompt.append({
                    "type": "image",
                    "mimeType": attachment.media_type,
                    "data": base64.b64encode(attachment.data).decode("ascii"),
                })
        turn = _Prompt(asyncio.get_running_loop().create_future() if self._version_two else None)
        self._prompt = turn

        def identify(native_id: int) -> None:
            turn.wire = f"acp:{self._acp.visit}:{native_id}"

        def seal() -> None:
            if turn.idle is None:
                turn.stream_closed = True

        try:
            cursor = await asyncio.to_thread(begin_prompt, self._home / ".gemini", self.thread_id)
            if not self.connected or self._acp.has_pending_requests:
                return Outcome("failed", "busy" if self.connected else "unavailable")
            _, reply = await self._acp.request("session/prompt", {
                "sessionId": self.thread_id, "prompt": prompt,
            }, on_id=identify, on_reply=seal)
            if turn.idle is not None:
                closed = asyncio.create_task(self._acp.closed.wait())
                try:
                    await asyncio.wait((turn.idle, closed), return_when=asyncio.FIRST_COMPLETED)
                    if not turn.idle.done():
                        raise ProtocolDefect("The ACP connection ended before the prompt became idle")
                    reply = turn.idle.result()
                finally:
                    closed.cancel()
                    await asyncio.gather(closed, return_exceptions=True)
            stop = reply.get("stopReason")
            if stop is None and self._version_two:
                stop = "end_turn"
            if not isinstance(stop, str):
                raise ProtocolDefect("The ACP prompt did not report a completion reason")
            outcome = ("failed" if turn.idle is not None and reply.get("error") is not None
                       else await asyncio.to_thread(prompt_outcome, cursor, stop))
            if outcome == "failed":
                result = Outcome("failed", "provider_error")
            elif outcome == "answered" and turn.item and not turn.tools:
                result = Outcome("answered", answer=turn.text)
                self.session.review_view.observe(
                    block("antigravity", self.thread_id, turn.wire, turn.item, "assistant",
                          hashlib.sha256(turn.text.encode()).hexdigest(), turn.text),
                    retain=True, rendered=True,
                )
            else:
                await self._acp.close()
                return Outcome("unknown", "provider_outcome_unconfirmed")
            self._last_result = action, turn.wire, result
            admitted(turn.wire, turn.wire)
            return result
        except asyncio.CancelledError:
            await self._acp.close()
            raise
        except (AcpResponseError, ProtocolDefect, OSError, RuntimeError, ValueError):
            await self._acp.close()
            return Outcome("unknown", "provider_lost")
        finally:
            self._prompt = None


@asynccontextmanager
async def open_antigravity(
    executable: Path,
    cwd: Path,
    session: SessionInteraction,
    *,
    home: Path,
    expected_account: str | None,
    executable_sha256: str,
    tier: str | None,
    grant: str,
    model: str | None = None,
    effort: str | None = None,
    resume: str | None = None,
) -> AsyncIterator[AntigravityWorker]:
    if not all(path.is_absolute() for path in (home, cwd, executable)):
        raise LaunchRefused("invalid_profile")
    if (expected_account is None) != (tier is None) or (
        expected_account is not None and not re.fullmatch(r"[a-f0-9]{64}", expected_account)
    ):
        raise LaunchRefused("subscriber_funding_unverified")
    cli_data = home / ".gemini/antigravity-cli"
    settings = (
        cli_data / MANAGED_SETTINGS_DIRECTORY / "settings.json"
        if expected_account is None else cli_data / "settings.json"
    )
    workspace = cwd.resolve(strict=True)
    permission = _check_policy(settings, workspace, grant)
    with executable.open("rb") as native:
        if hashlib.file_digest(native, "sha256").hexdigest() != executable_sha256:
            raise LaunchRefused("unqualified_executable")
    # Stock keeps login and history in app data. Only the settings are per visit.
    with TemporaryDirectory(dir=cli_data, prefix="skid-visit-") as directory:
        visit = Path(directory)
        (visit / "settings.json").write_text(json.dumps({
            "auth": {"type": "oauth-personal"},
            "useG1Credits": False,
            "enableTerminalSandbox": True,
            "toolPermission": permission,
            "trustedWorkspaces": [str(workspace)],
        }), encoding="utf-8")
        process = await ManagedProcess.spawn(
            (str(executable), "acp", "--stdio", "--sandbox", "--gemini-dir", str(home / ".gemini"),
             "--app-data-dir", "antigravity-cli", "--include-default-customizations=false",
             "--cli_dir_name", visit.name),
            cwd=cwd, environment={
                "HOME": str(home), "PATH": "/usr/bin:/bin", "LANG": "C.UTF-8",
                "AGY_CLI_DISABLE_AUTO_UPDATE": "true", "BROWSER": "/usr/bin/false",
            },
            limits=ProcessLimits(max_stderr_bytes=64 << 10, termination_grace_seconds=2.0),
            stdout_line_limit=_MAX_FINAL_TEXT_BYTES,
        )
        acp = AcpConnection(process)
        worker = AntigravityWorker(acp, session, cwd, home, settings, grant, permission)
        async with acp.listen(on_notification=worker.on_notification, on_request=worker.on_request):
            try:
                async with asyncio.timeout(90):
                    await worker.open(expected_account, tier, model, effort, resume)
            except (AcpResponseError, ProtocolDefect, OSError, TimeoutError, ValueError):
                raise LaunchRefused("provider_unavailable") from None
            if session.bind_native_view:
                session.bind_native_view(worker.thread_id)
            yield worker
