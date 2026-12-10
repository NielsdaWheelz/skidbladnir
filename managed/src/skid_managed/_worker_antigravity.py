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
from time import monotonic
from typing import TYPE_CHECKING, Any, cast

from ._acp import AcpConnection, AcpRequest, AcpResponseError
from ._antigravity_history import begin_prompt, prompt_outcome
from ._input_attachments import ANTIGRAVITY_IMAGE, ComposedInput, Input, require_input
from ._limits import _MAX_FINAL_TEXT_BYTES
from ._process import ManagedProcess, ProcessLimits
from ._request_forms import parse_form
from ._requests import (
    LINE_LIMIT,
    REVIEW_TEXT_LIMIT,
    Approval,
    Choice,
    ChoiceAnswer,
    ChoiceField,
    CommandOperation,
    Display,
    Field,
    FieldsAnswer,
    Option,
    OptionAnswer,
    Question,
    RequestClosed,
    Requester,
    Requests,
    UnknownOperation,
    single_line,
)
from ._review_items import block, visible_text
from ._review_steps import State, Verb, activity, typed_row
from ._selection import Selection, selection
from ._session_view import SessionView
from .errors import LaunchRefused, ProtocolDefect, UnsupportedCapability
from .worker import Outcome

if TYPE_CHECKING:
    from ._requests import OptionKind

MANAGED_SETTINGS_DIRECTORY = "skid-managed"
_IMAGE_FRAME_LIMIT = 16 << 20
_TOOL_VERBS: dict[str, Verb] = {
    "read": "read", "edit": "edit", "delete": "edit", "move": "edit", "search": "search",
    "execute": "run", "fetch": "fetch", "think": "think", "switch_mode": "sys",
}
_HARNESS_UPDATES = {
    "available_commands_update", "compaction_summary_chunk", "compaction_update",
    "config_option_update", "current_mode_update", "session_info_update", "state_update",
    "usage_update",
}


def _object(value: object) -> dict[str, Any]:
    return value if isinstance(value, dict) else {}


def _text(*values: object) -> str:
    return next((value for value in values if isinstance(value, str) and value), "")


def _part(row: dict[str, Any] | None, kind: str) -> str:
    if row is not None and (span := row["step"].get(kind)):
        return row["visibleText"].encode()[span["startByte"]:span["endByte"]].decode()
    return ""


def _plan(value: object, title: str) -> tuple[str, str, dict[str, int] | None]:
    if not isinstance(value, list):
        return "plan", "", None
    entries = [(entry[title], entry.get("status")) for entry in map(_object, value)
               if isinstance(entry.get(title), str)]
    current = next((text for text, status in entries if status == "in_progress"), "plan")
    progress = {"current": sum(status in ("done", "completed") for _, status in entries), "total": len(entries)}
    return current, "\n".join(text for text, _ in entries), progress if entries else None


def _funding_settings(path: Path) -> dict[str, Any]:
    try:
        settings = json.loads(path.read_bytes())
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
    return settings


def _check_policy(settings_path: Path, cwd: Path | None, grant: str) -> None:
    settings = _funding_settings(settings_path)
    trusted = settings.get("trustedWorkspaces")
    if (
        grant != "interactive-profile"
        or settings.get("enableTerminalSandbox") is not True
        or settings.get("toolPermission") not in ("strict", "request-review")
        or not isinstance(trusted, list)
        or any(not isinstance(path, str) or not os.path.isabs(path) or os.path.normpath(path) != path
               for path in trusted)
    ):
        raise LaunchRefused("unsupported_grant")
    if cwd is not None and str(cwd.resolve(strict=True)) not in trusted:
        raise LaunchRefused("workspace_untrusted")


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
    reply: dict[str, Any] | None = None
    next_segment: bool = False
    stream_closed: bool = False
    tools: dict[str, tuple[dict[str, Any], float]] = field(default_factory=dict)
    thought: dict[str, Any] | None = None
    ordinal: int = 0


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
        self, acp: AcpConnection, session: SessionView, cwd: Path, home: Path, settings: Path,
        grant: str, requests: Requests,
    ) -> None:
        self._acp = acp
        self.requests = requests
        self.session = session
        self._cwd = cwd
        self._home = home
        self._settings = settings
        self._grant = grant
        self.review_workspace = str(cwd)
        self.check_input_owner: Callable[[str, str | None], None] = lambda _action, _operation: None
        self.thread_id = ""
        self._version_two = False
        self._session_close = False
        self._image_input = False
        self._ready = False
        self._config: list[dict[str, Any]] = []
        self._startup_config: dict[str, object] | None = None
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

    @property
    def model(self) -> str:
        value = self._selection("model").get("currentValue") if self.connected else None
        return value if isinstance(value, str) else ""

    @property
    def effort(self) -> str:
        value = self._selection("thought_level").get("currentValue") if self.connected else None
        return value if isinstance(value, str) else ""

    async def inventory_selection(self, _budget_ms: int) -> Selection:
        return selection(self.model, self.effort)

    def qualification_settings(self) -> dict[str, object]:
        return {
            "model": self.model,
            "effort": self.effort,
            "model_provider": "oauth-personal",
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
        except (AcpResponseError, TimeoutError) as error:
            raise ProtocolDefect("Stock did not confirm the exact conversation close") from error
        if receipt or saved != await asyncio.to_thread(begin_prompt, profile, self.thread_id):
            raise ProtocolDefect("The closed conversation archive did not match")
        await self._acp.finish()
        return True

    async def close_selected(self) -> bool:
        if self._session_close and self.connected:
            try:
                async with asyncio.timeout(2):
                    _, receipt = await self._acp.request("session/close", {"sessionId": self.thread_id})
                    if not receipt:
                        return True
            except (AcpResponseError, ProtocolDefect, TimeoutError):
                pass
        # ACP was launched as a dedicated stdio child, never a profile daemon.
        await self._acp.close()
        return True

    async def open(self, expected_account: str | None, tier: str | None, model: str | None,
                   effort: str | None, resume: str | None) -> None:
        # T3 sends both initialize shapes. Some stock agents report version 2
        # while still using the v1 fields and authenticate method.
        client = {"name": "skid", "title": "Skid", "version": "1"}
        _, initialized = await self._acp.request("initialize", {
            "protocolVersion": 2, "info": client, "capabilities": {"elicitation": {"form": {}}}, "clientInfo": client,
            "clientCapabilities": {
                "fs": {"readTextFile": False, "writeTextFile": False},
                "terminal": False, "session": {"notices": {}, "compaction": {}}, "elicitation": {"form": {}},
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
        def collect_after_reply(_raw: bytes) -> None:
            self._startup_config = {}

        try:
            _, opened = await self._acp.request(method, parameters, on_reply=collect_after_reply)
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
                _, opened = await self._acp.request(method, parameters, on_reply=collect_after_reply)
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
        if tier is not None and (
            not isinstance(effective_tier, str) or not effective_tier or effective_tier != tier
        ):
            raise LaunchRefused("tier_unverified")

        self.thread_id = native
        self._set_config(opened.get("configOptions", []))
        if self._startup_config is not None and native in self._startup_config:
            self._set_config(self._startup_config[native])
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
            reply_revision = -1

            def note_reply(_raw: bytes) -> None:
                nonlocal reply_revision
                reply_revision = self._config_revision

            _, selected = await self._acp.request("session/set_config_option", params, on_reply=note_reply)
            if self._config_revision == reply_revision:
                self._set_config(selected.get("configOptions", []))
        if any(
            self._selection(category, config_id).get("currentValue") != expected
            for category, (config_id, expected) in selections.items()
        ):
            raise LaunchRefused("selection_unverified")
        self._ready = True

    def _set_config(self, options: object) -> None:
        self._config = [entry for entry in options if isinstance(entry, dict)] if isinstance(options, list) else []
        self._config_revision += 1

    def _selection(self, category: str, config_id: str | None = None) -> dict[str, Any]:
        options = [
            option for option in self._config
            if option.get("category") == category
        ]
        key = "configId" if self._version_two else "id"
        if (
            len(options) == 1 and options[0].get("type") == "select"
            and (config_id is None or options[0].get(key) == config_id)
        ):
            return options[0]
        return {}

    def on_notification(self, method: str, params: dict[str, Any], raw: bytes) -> None:
        native, update = params.get("sessionId"), _object(params.get("update"))
        kind = update.get("sessionUpdate") if method == "session/update" else method
        if not isinstance(kind, str):
            kind = "unknown session update"
        if _object(params.get("_meta")).get("isReplay") is True:
            return  # Resume does not claim an authoritative transcript replay.
        if not self.thread_id and isinstance(native, str) and kind == "config_option_update" and self._startup_config is not None:
            self._startup_config[native] = update.get("configOptions")
        if not self.thread_id or native not in (None, self.thread_id) or (
            method == "session/update" and native != self.thread_id
        ):
            return
        native = self.thread_id
        if kind == "config_option_update":
            self._set_config(update.get("configOptions"))
        turn = self._prompt
        if turn is not None and not turn.wire:
            turn = None
        if turn is not None and turn.stream_closed:
            turn = None
        view = self.session.review_view
        if kind not in ("agent_thought_chunk", "agent_message_chunk") and turn is not None:
            turn.thought = None
        if kind in ("tool_call", "tool_call_update") and turn is not None:
            tool = update.get("toolCallId")
            if isinstance(tool, str) and tool:
                self._observe_tool(turn, tool, update, raw)
                return
        if kind in ("compaction_update", "compaction_summary_chunk") and turn is not None:
            if isinstance(compaction := update.get("compactionId"), str) and compaction:
                self._observe_tool(turn, "compaction:" + compaction,
                                   {**update, "title": "compaction", "kind": "switch_mode"}, raw)
                return
        if turn is not None and kind == "agent_message_chunk":
            content = _object(update.get("content"))
            if content.get("type") == "text" and isinstance(text := content.get("text"), str):
                turn.thought = None
                turn.size += len(text.encode())
                if turn.size > _MAX_FINAL_TEXT_BYTES:
                    raise ProtocolDefect("The ACP answer exceeded the result limit")
                if not turn.item or turn.next_segment:
                    if turn.reply is not None:
                        view.observe({**turn.reply, "step": {**turn.reply["step"], "state": "done"}},
                                     retain=True, rendered=True)
                    turn.next_segment = False
                    turn.text = ""
                    turn.item = f"assistant:{native}:runtime:{self._acp.visit}:segment:{self._segment}"
                    self._segment += 1
                turn.text += text
                row = typed_row(block("antigravity", native, turn.wire, turn.item, "assistant", None, turn.text),
                                "reply", {"state": "running"}, actor="agent", observed=True)
                if turn.reply is not None and turn.reply["id"] == row["id"] and (at := turn.reply["step"].get("at")):
                    row["step"]["at"] = at
                turn.reply = row
                view.observe(row, retain=True, rendered=True, raw=raw)
                return
        if turn is not None:
            turn.ordinal += 1
            address = turn.wire
            item = f"{address}:{kind}:{turn.ordinal}"
        else:
            address = f"session:{self._acp.visit}"
            item = f"{address}:{hashlib.sha256(raw).hexdigest()}"
        verb: Verb = "other"
        obj, body = kind.replace("_", " "), ""
        timestamp = update.get("timestamp")
        if kind == "agent_thought_chunk":
            verb = "think"
            text = _object(update.get("content")).get("text")
            body = text if isinstance(text, str) else ""
            if turn and turn.thought is not None:
                item = turn.thought["id"]
                body = turn.thought["visibleText"] + body
            obj = body.partition(". ")[0].partition("\n")[0] or "thought"
        elif kind == "plan":
            verb = "plan"
            obj, body, progress = _plan(update.get("entries"), "content")
        elif kind in _HARNESS_UPDATES:
            verb = "sys"
            detail = update.get("summary") or update.get("message") or update.get("state")
            body = detail if isinstance(detail, str) else ""
        elif kind in ("agent_message_chunk", "user_message_chunk"):
            verb = "see"
            obj = str(_object(update.get("content")).get("type") or kind)
        row = activity("antigravity", native, address, item, kind, verb, obj, text=body,
                       timestamp=timestamp, observed=True)
        if kind == "plan" and progress:
            row["step"]["plan"] = progress
        if turn and kind == "agent_thought_chunk":
            turn.thought = row
        view.observe(row, retain=True, rendered=True, raw=raw)
        if turn is not None and kind == "state_update" and turn.idle and update.get("state") == "idle":
            turn.stream_closed = True
            turn.idle.set_result(update)

    def _observe_tool(self, turn: _Prompt, tool: str, update: dict[str, Any], raw: bytes) -> None:
        view = self.session.review_view
        previous, started = turn.tools.get(tool, (None, monotonic()))
        facts = previous["step"] if previous else {}
        status = update.get("status")
        state: State = {"completed": "done", "failed": "failed", "cancelled": "stopped",
                        "pending": "running", "in_progress": "running"}.get(
                            status if isinstance(status, str) else "", facts.get("state", "running"))
        label = _text(update.get("title"), facts.get("object"), "tool call")
        native_kind = update.get("kind")
        verb = facts.get("verb") or _TOOL_VERBS.get(native_kind if isinstance(native_kind, str) else "", "call")
        if label == "Run update_steps":
            verb = "plan"
        if previous is None and verb != "plan":
            turn.next_segment = True
        arguments, output = _object(update.get("rawInput")), _object(update.get("rawOutput"))
        content = update.get("content")
        parts = list(map(_object, content)) if isinstance(content, list) else None
        body = next(
            (value for value in (output.get("combinedOutput"), output.get("formatted_output"), output.get("output"),
                                 output.get("stdout"), update.get("rawOutput"), content)
             if isinstance(value, str)),
            None,
        )
        if body is None:
            if parts is not None:
                body = "\n".join(text for part in parts
                                 if isinstance(text := _object(part.get("content")).get("text"), str))
            else:
                body = _part(previous, "output")
        changes = [part for part in parts or () if part.get("type") == "diff"]
        locations = update.get("locations")
        paths = list(dict.fromkeys(
            path for entry in [*(locations if isinstance(locations, list) else ()), *changes]
            if isinstance(path := _object(entry).get("path"), str) and os.path.isabs(path)
        ))
        if not paths and not isinstance(locations, list):
            paths = facts.get("paths", [])
        if paths and verb in ("read", "edit", "write"):
            label = paths[0] if len(paths) == 1 else f"{len(paths)} files"
        excerpt = _part(previous, "diff")
        if parts is not None:
            # Antigravity can supply snippets, not a located patch or exact line counts.
            excerpt = "\n\n".join(
                path + "\n" + (f"before · provider excerpt\n{old}\n"
                                 if isinstance(old := change.get("oldText"), str) else "")
                + f"after · provider excerpt\n{new}"
                for change in changes
                if isinstance(path := change.get("path"), str) and os.path.isabs(path)
                and isinstance(new := change.get("newText"), str)
            )
        command = directory = ""
        if verb == "run":
            command = _text(arguments.get("CommandLine"), arguments.get("command_line"), arguments.get("commandLine"),
                            arguments.get("command"), output.get("commandLine"), _part(previous, "input"))
            directory = _text(arguments.get("Cwd"), arguments.get("WorkingDirectory"), arguments.get("working_dir"),
                              arguments.get("workingDir"), arguments.get("cwd"), output.get("workingDir"), facts.get("directory"))
            label = command or label
        progress = facts.get("plan")
        if verb == "plan":
            if isinstance(supplied := arguments.get("steps"), list):
                label, body, progress = _plan(supplied, "title")
            elif progress:
                body = _part(previous, "output")
        segments = [(kind, visible) for kind, text in
                    (("input", command), ("output", body), ("diff", excerpt)) if (visible := visible_text(text))]
        row = activity("antigravity", self.thread_id, turn.wire, f"{turn.wire}:tool:{tool}",
                       "tool_call", verb, label, text="\n".join(text for _, text in segments), state=state,
                       timestamp=update.get("timestamp"), observed=True)
        new = row["step"]
        if facts.get("at"):
            new["at"] = facts["at"]
        offset = 0
        new.pop("body", None)
        for kind, text in segments:
            end = offset + len(text.encode())
            new[kind] = {"startByte": offset, "endByte": end}
            if kind != "input":
                new["body"] = new[kind]
            offset = end + 1
        if paths:
            new["paths"] = paths
        if directory:
            new["directory"] = visible_text(directory)
        if progress:
            new["plan"] = progress
        exit_code = next((value for value in (output.get("exitCode"), output.get("exit_code"), facts.get("exit"))
                          if type(value) is int), None)
        if exit_code is not None:
            new["exit"] = exit_code
            if exit_code:
                new["state"] = "failed"
        if type(duration := update.get("durationMs")) is int and duration >= 0:
            new["took"] = {"millis": duration, "source": "provider"}
        elif previous is not None:
            new["took"] = {"millis": int((monotonic() - started) * 1000), "source": "observed"}
        turn.tools[tool] = row, started
        view.observe(row, retain=True, rendered=True, raw=raw)

    async def on_request(self, request: AcpRequest) -> None:
        form_request = request.method == "elicitation/create"
        if not form_request and request.method != "session/request_permission":
            await request.reject(-32601, "Method not found")
            return
        params = request.params
        cancelled: dict[str, Any] = {"action": "cancel"} if form_request else {"outcome": {"outcome": "cancelled"}}
        if not self._ready or request.repeated or params.get("sessionId") != self.thread_id:
            await request.respond(cancelled)
            return
        try:
            await asyncio.to_thread(_check_policy, self._settings, self._cwd, self._grant)
        except (LaunchRefused, OSError):
            await request.respond(cancelled)
            raise ProtocolDefect("Antigravity launch authority changed") from None
        if request.cancelled:
            await request.respond(cancelled)
            return
        context = f"main turn · in {self._cwd}"
        check = None
        form = None
        native_choices = {}
        command = ""
        body: Approval | Question
        if form_request:
            message = params.get("message")
            if params.get("mode") != "form" or not isinstance(message, str) or not message:
                await request.reject(-32602, "Expected a session-bound form")
                return
            exits = (Option("decline", "reject_once", "decline", False), Option("cancel", "stop", "cancel", False))
            try:
                form = parse_form(params.get("requestedSchema"), exits)
            except ValueError:
                await request.reject(-32602, "Unsupported elicitation schema")
                return
            title = message
            if form.fields:
                body = Question(form.fields, form.exits)
                check = form.check
            else:
                body = Approval(UnknownOperation(request.method, message), (Option("allow", "allow_once", "allow once", False), *exits))
        else:
            tool = _object(params.get("toolCall"))
            subject = _object(params.get("subject"))
            if self._version_two:
                tool = _object(subject.get("toolCall")) or subject
            tool_id = _text(tool.get("toolCallId"))
            if not tool_id and subject.get("type") != "command":
                await request.respond(cancelled)
                return
            values = params.get("options")
            if not isinstance(values, list) or not values:
                await request.reject(-32602, "Expected native permission choices")
                return
            options = []
            warnings = []
            for number, native in enumerate(map(_object, values), 1):
                key, label, kind = native.get("optionId"), native.get("name"), native.get("kind")
                if not isinstance(key, str) or not key or not isinstance(label, str) or not label or key in native_choices.values():
                    await request.reject(-32602, "Invalid or repeated native permission choice")
                    return
                ident = str(number)
                native_choices[ident] = key
                option = cast("OptionKind", kind) if kind in ("allow_once", "allow_always", "reject_once", "reject_always") else "other"
                options.append(Option(ident, option, single_line(label), False))
                warning = _object(_object(native.get("_meta")).get("agy.security.warning"))
                if text := _text(warning.get("message"), warning.get("title")):
                    warnings.append(f"{label}: {text}")
            title = _text(params.get("title"), tool.get("title"), "tool approval")
            if tool_id.startswith("interaction_"):
                body = Question((Field("choice", title, True, ChoiceField(
                    tuple(Choice(option.id, option.label) for option in options),
                    multi=False, other=False, secret=False, note=False, attachments=False,
                )),), (Option("cancel", "stop", "cancel", False),))
            else:
                # The first focused choice cannot grant lasting permission. Leave the remaining native order intact.
                stop = Option("stop", "stop", "deny and stop the turn", False)
                first = next((i for i, option in enumerate(options) if option.kind in ("allow_once", "reject_once")), None)
                options = [stop, *options] if first is None else [options.pop(first), *options, stop]
                inputs = _object(tool.get("rawInput"))
                command = _text(subject.get("command"), inputs.get("CommandLine"), inputs.get("commandLine"), inputs.get("command"))
                operation = UnknownOperation(request.method, title)
                if command and (subject.get("type") == "command" or tool.get("kind") == "execute"):
                    cwd = _text(subject.get("cwd"), inputs.get("Cwd"), inputs.get("cwd"), str(self._cwd))
                    operation = CommandOperation(command, cwd)
                    command_line = single_line(f"run {command}")
                    title = command_line if len(command_line.encode()) <= LINE_LIMIT else "run command"
                else:
                    command = ""
                body = Approval(operation, tuple(options))
            if warnings:
                context = " · ".join([context, *warnings])
        if command:
            raw_detail = context
        else:
            raw_detail = (title + "\n\n" + json.dumps(params, ensure_ascii=False, indent=2)).replace("\0", "\\0")
        details = raw_detail.encode()
        if len(details) > REVIEW_TEXT_LIMIT:
            prefix = details[:REVIEW_TEXT_LIMIT - 48].decode(errors="ignore")
            raw_detail = f"{prefix}\n… {len(details) - len(prefix.encode())} bytes omitted"

        def line(text: str) -> str:
            data = single_line(text).encode()
            if len(data) <= LINE_LIMIT:
                return data.decode()
            head = data[:LINE_LIMIT - 48].decode(errors="ignore")
            return f"{head} … {len(data) - len(head.encode())} bytes in details"

        display = Display(line(title), line(context), details=raw_detail)
        try:
            asked = self.requests.ask(Requester("", "main turn"), display, body, check=check)
        except ValueError:
            await request.reject(-32602, "The native choices did not fit a valid request")
            return
        except RequestClosed:
            await request.respond(cancelled)
            return
        question = isinstance(body, Question)
        turn = self._prompt.wire if self._prompt and self._prompt.wire else f"session:{self._acp.visit}"
        view = self.session.review_view
        pending = activity("antigravity", self.thread_id, turn, f"{turn}:request:{asked.handle}",
                           "question_request" if question else "approval_request", "ask" if question else "call",
                           display.summary, state="running", observed=True)
        watch = {**pending, "step": {**pending["step"], "request": asked.handle}}
        state: State = "unknown"
        decision = ""
        try:
            with asked:
                request.on_cancel(lambda: self.requests.withdraw(asked.handle))
                view.observe(watch, retain=True, rendered=True, raw=request.raw)
                answered = (await asked.answer()).answer.body
                if form is not None:
                    if isinstance(answered, FieldsAnswer):
                        result = {"action": "accept", "content": form.content(answered)}
                    else:
                        result = {"action": "accept", "content": {}} if answered.id == "allow" else {"action": answered.id}
                    receive = result["action"] == "accept"
                elif isinstance(answered, FieldsAnswer):
                    choice = answered.values["choice"]
                    assert isinstance(choice, ChoiceAnswer)
                    result = {"outcome": {"outcome": "selected", "optionId": native_choices[choice.chosen[0]]}}
                    receive = True
                elif isinstance(answered, OptionAnswer) and answered.id in native_choices:
                    assert isinstance(body, Approval)
                    option = next(option for option in body.options if option.id == answered.id)
                    result = {"outcome": {"outcome": "selected", "optionId": native_choices[answered.id]}}
                    receive = option.kind not in ("reject_once", "reject_always")
                    decision = option.label
                else:
                    result = cancelled
                    receive = False
                if isinstance(answered, OptionAnswer) and answered.id == "stop" and form is None:
                    def begin_stop() -> None:
                        asked.writing()
                        request.on_cancel(None)
                        if not self._version_two:
                            self._acp.cancel_other_permissions(request)

                    await self._acp.notify("session/cancel", {"sessionId": self.thread_id}, before_send=begin_stop)
                    await request.respond(result)
                else:
                    await request.respond(result, before_send=asked.writing)
                asked.wrote()
                state = "done" if receive else "declined"
        except RequestClosed:
            await request.respond(cancelled)
        finally:
            request.on_cancel(None)
            view.observe({**pending, "step": {**pending["step"], "state": state}}, retain=True, rendered=True)
        if state != "unknown":
            row = activity("antigravity", self.thread_id, turn, pending["id"] + "/decision", "request_decision",
                           "answer" if question else "allow" if state == "done" else "deny", display.summary,
                           text=decision, observed=True)
            row["step"]["actor"] = {"kind": "owner"}
            view.observe(row, retain=True, rendered=True)

    async def run(self, text: Input, admitted: Callable[[str, str], None], action: str) -> Outcome:
        if self.busy() or not self.connected:
            return Outcome("failed", "busy" if self.busy() else "unavailable")
        self.validate_input(text, "send")
        try:
            _check_policy(self._settings, self._cwd, self._grant)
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
        view = self.session.review_view
        state: State = "unknown"

        def identify(native_id: int) -> None:
            turn.wire = f"acp:{self._acp.visit}:{native_id}"
            if view.history is not None:
                view.history.reserve_positions([turn.wire])
            view.observe_turn(self.thread_id, {"id": turn.wire, "state": "running",
                                              "model": self.model, "effort": self.effort})

        def seal(raw: bytes) -> None:
            if turn.idle is None:
                turn.stream_closed = True
            record = activity("antigravity", self.thread_id, turn.wire, turn.wire + "/result", "prompt_result",
                              "sys", "prompt result", observed=True)
            view.observe(record, retain=True, rendered=True, raw=raw)

        try:
            cursor = await asyncio.to_thread(begin_prompt, self._home / ".gemini", self.thread_id)
            if not self.connected or self._acp.has_pending_requests:
                return Outcome("failed", "busy" if self.connected else "unavailable")
            self.check_input_owner(action, None)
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
                state = "failed"
            elif outcome == "answered" and turn.item and not any(
                row["step"]["state"] == "running" and row["step"]["verb"] != "plan" for row, _ in turn.tools.values()
            ):
                result = Outcome("answered", answer=turn.text)
                state = "done"
            else:
                await self._acp.close()
                return Outcome("unknown", "provider_outcome_unconfirmed")
            self._last_result = action, turn.wire, result
            admitted(turn.wire, turn.wire)
            view.observe_turn(self.thread_id, {"id": turn.wire, "state": state})
            return result
        except asyncio.CancelledError:
            await self._acp.close()
            raise
        except (AcpResponseError, ProtocolDefect, OSError, RuntimeError, ValueError):
            await self._acp.close()
            return Outcome("unknown", "provider_lost")
        finally:
            if turn.item:
                end = hashlib.sha256(turn.text.encode()).hexdigest() if state == "done" else None
                row = typed_row(block("antigravity", self.thread_id, turn.wire, turn.item, "assistant", end, turn.text),
                                "reply", {"state": state}, actor="agent", observed=True)
                if turn.reply and (at := turn.reply["step"].get("at")):
                    row["step"]["at"] = at
                view.observe(row, retain=True, rendered=True)
            for row, _ in turn.tools.values():
                if row["step"]["state"] == "running":
                    step = {**row["step"], "state": "failed" if state == "failed" else "unknown"}
                    view.observe({**row, "step": step}, retain=True, rendered=True)
            if view.history:
                view.history.reserved_positions.pop(turn.wire, None)
            self._prompt = None


@asynccontextmanager
async def open_antigravity(
    executable: Path,
    cwd: Path,
    session: SessionView,
    *,
    home: Path,
    requests: Requests,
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
    cli_options = ()
    if expected_account is None:
        cli_data /= MANAGED_SETTINGS_DIRECTORY
        cli_options = ("--cli_dir_name", MANAGED_SETTINGS_DIRECTORY)
    settings = cli_data / "settings.json"
    _check_policy(settings, cwd, grant)
    with executable.open("rb") as native:
        if hashlib.file_digest(native, "sha256").hexdigest() != executable_sha256:
            raise LaunchRefused("unqualified_executable")
    process = await ManagedProcess.spawn(
        (str(executable), "acp", "--stdio", "--sandbox", "--gemini-dir", str(home / ".gemini"),
         "--app-data-dir", "antigravity-cli", "--include-default-customizations=false", *cli_options),
        cwd=cwd, environment={
            "HOME": str(home), "PATH": "/usr/bin:/bin", "LANG": "C.UTF-8",
            "AGY_CLI_DISABLE_AUTO_UPDATE": "true", "BROWSER": "/usr/bin/false",
        },
        limits=ProcessLimits(max_stderr_bytes=64 << 10, termination_grace_seconds=2.0),
        stdout_line_limit=_MAX_FINAL_TEXT_BYTES,
    )
    acp = AcpConnection(process)
    worker = AntigravityWorker(acp, session, cwd, home, settings, grant, requests)
    async with acp.listen(on_notification=worker.on_notification, on_request=worker.on_request):
        try:
            async with asyncio.timeout(90):
                await worker.open(expected_account, tier, model, effort, resume)
        except (AcpResponseError, ProtocolDefect, OSError, TimeoutError, ValueError):
            raise LaunchRefused("provider_unavailable") from None
        if session.bind_native_view:
            session.bind_native_view(worker.thread_id)
        if resume:
            session.review_view.note_gap("native_history_unavailable")
        yield worker
