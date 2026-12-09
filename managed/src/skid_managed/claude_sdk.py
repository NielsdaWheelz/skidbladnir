"""Managed Claude SDK transport, native request bindings and retained history."""

from __future__ import annotations

import asyncio
import importlib
import json
from collections import deque
from collections.abc import AsyncIterator, Callable
from contextlib import suppress
from dataclasses import dataclass, replace
from pathlib import Path
from typing import Any

from ._claude_guidance import ClaudeApprovalGuidance
from ._claude_history import ClaudeHistory
from ._claude_resume_dialog import ClaudeResumeDialogs
from ._review_steps import ProviderRecord
from .errors import NativeWriterExitUnconfirmed


@dataclass(frozen=True)
class _PermissionRequest:
    tool_id: str
    system_received: int
    may_add_rules: bool
    may_offer_whole_tool: bool
    raw: bytes | None


class ClaudePermissionRequests:
    """Join the SDK callback's tool ID to the CLI's outstanding control request."""

    def __init__(
        self, thread: str, submitted: Callable[[str, str], None], closed: Callable[[str], None]
    ) -> None:
        self.thread = thread
        self.system_received = 0
        self.system_projected = 0
        self.tools: dict[str, _PermissionRequest] = {}
        self.owner_answers: dict[str, Callable[[], bool]] = {}
        self.submitted = submitted
        self.closed = closed

    def prepare_answer(self, identifier: str, enabled: Callable[[], bool]) -> None:
        if not enabled():
            # The SDK handles cancellation without answering on the owner's behalf.
            raise asyncio.CancelledError
        if identifier:
            self.owner_answers[identifier] = enabled

    def for_tool(self, tool_id: str | None) -> str:
        matches = [request for request, ask in self.tools.items() if ask.tool_id == tool_id]
        return matches[0] if len(matches) == 1 else ""

    def awaiting_work(self, request: str) -> bool:
        matched = self.tools.get(request)
        return matched is not None and self.system_projected < matched.system_received

    def received(self, packet: dict[str, Any]) -> None:
        if packet.get("type") == "system" and packet.get("session_id") == self.thread:
            self.system_received += 1
            return
        identifier = packet.get("request_id")
        if not isinstance(identifier, str) or not identifier:
            return
        if packet.get("type") == "control_cancel_request":
            self.owner_answers.pop(identifier, None)
            if self.tools.pop(identifier, None) is not None and self.closed is not None:
                # Let the SDK cancel its pending coroutine even if saving the receipt fails.
                asyncio.get_running_loop().call_soon(self.closed, identifier)
            return
        request = packet.get("request")
        if (
            packet.get("type") == "control_request"
            and isinstance(request, dict)
            and request.get("subtype") == "can_use_tool"
            and isinstance(tool := request.get("tool_use_id"), str)
            and tool
        ):
            # The typed SDK callback drops these native policy fields.
            self.tools[identifier] = _PermissionRequest(
                tool,
                self.system_received,
                not any(request.get(key) for key in (
                    "suppress_always_allow_rule", "managed_rules_only", "requires_user_interaction",
                    "server_policy_ask_only", "plan_floor_ask_only", "matched_ask_rule", "hook_asked",
                )),
                request.get("decision_reason_type") in (None, "other")
                and not request.get("blocked_path"),
                getattr(packet, "raw", None),
            )

    def wrote(self, identifier: str, response: dict[str, Any]) -> None:
        answer = response.get("response")
        if (
            response.get("subtype") == "success"
            and isinstance(answer, dict)
            and answer.get("behavior") in ("allow", "deny")
        ):
            # A local ledger failure cannot turn a drained success into a second
            # (error) response from the SDK to the same native request.
            asyncio.get_running_loop().call_soon(self.submitted, identifier, answer["behavior"])
        elif response.get("subtype") == "error":
            asyncio.get_running_loop().call_soon(self.closed, identifier)


def session_client(
    options,
    directory: Path | None = None,
    *,
    permissions: ClaudePermissionRequests | None = None,
    guidance: ClaudeApprovalGuidance | None = None,
    resume_dialogs: ClaudeResumeDialogs | None = None,
    prompt_suggestions: bool | None = None,
):
    """Use the pinned SDK transport with Skid's native control handlers."""
    from anyio import EndOfStream
    from anyio.streams.text import TextReceiveStream
    from claude_agent_sdk import ClaudeSDKClient, ClaudeSDKError
    from claude_agent_sdk._internal.transport.subprocess_cli import SubprocessCLITransport, _LineFramer

    class RecordStream(TextReceiveStream):
        def __init__(self, source: TextReceiveStream) -> None:
            super().__init__(source.transport_stream)
            self.lines: deque[bytes] = deque()
            self.framer = _LineFramer()

        async def receive(self) -> str:
            try:
                chunk = await super().receive()
            except EndOfStream:
                tail = self.framer.flush()
                if tail.lstrip().startswith("{"):
                    self.lines.append(tail.encode())
                raise
            # The SDK owns parsing, bounds and control-packet handling. Match
            # its framing without stripping the retained provider record.
            self.lines.extend((line + "\n").encode() for line in self.framer.push(chunk)
                              if line.lstrip().startswith("{"))
            return chunk

    class SessionTransport(SubprocessCLITransport):
        attest = directory is not None
        advertise_dialog = resume_dialogs is not None
        configure_suggestions = prompt_suggestions is not None
        initialize_id = ""

        async def connect(self) -> None:
            await super().connect()
            if self._stdout_stream is not None:
                self._stdout_stream = RecordStream(self._stdout_stream)

        async def read_messages(self) -> AsyncIterator[dict[str, Any]]:
            stream = self._stdout_stream
            try:
                async for packet in super().read_messages():
                    if isinstance(stream, RecordStream):
                        packet = ProviderRecord(packet, stream.lines.popleft())
                    if resume_dialogs:
                        if resume_dialogs.receive(packet, self.write):
                            continue
                        response = packet.get("response")
                        if (
                            self.initialize_id
                            and packet.get("type") == "control_response"
                            and isinstance(response, dict)
                            and response.get("request_id") == self.initialize_id
                        ):
                            self.initialize_id = ""
                            if response.get("subtype") == "success":
                                for frame in response.get("pending_user_dialog_requests") or ():
                                    if (
                                        isinstance(frame, dict)
                                        and frame.get("type") == "control_request"
                                    ):
                                        resume_dialogs.receive(frame, self.write)
                    if permissions is not None:
                        permissions.received(packet)
                    if guidance is not None and guidance.notes:
                        guidance.received(packet)
                    yield packet
            finally:
                if resume_dialogs:
                    await resume_dialogs.close()

        async def write(self, data: str) -> None:
            response = None
            hook_request = None
            if (
                self.attest
                or self.advertise_dialog
                or self.configure_suggestions
                or permissions is not None
                and permissions.tools
                or guidance is not None
                and guidance.hooks
            ):
                packet = json.loads(data)
                request = packet.get("request")
                if (
                    (self.attest or self.advertise_dialog or self.configure_suggestions)
                    and packet.get("type") == "control_request"
                    and isinstance(request, dict)
                    and request.get("subtype") == "initialize"
                ):
                    if self.configure_suggestions:
                        self.configure_suggestions = False
                        request["promptSuggestions"] = prompt_suggestions
                    if self.attest:
                        self.attest = False
                        request["workspaceTrust"] = {"accepted": True, "directory": str(directory)}
                    if self.advertise_dialog:
                        self.advertise_dialog = False
                        self.initialize_id = packet["request_id"]
                        request["supportedDialogKinds"] = ["resume_return"]
                    data = json.dumps(packet, separators=(",", ":")) + "\n"
                elif packet.get("type") == "control_response":
                    response = packet.get("response")
                    if guidance is not None and isinstance(response, dict):
                        hook_request, changed = guidance.begin(response)
                        if changed:
                            data = json.dumps(packet, separators=(",", ":")) + "\n"
            permission_request: tuple[str, dict[str, Any]] | None = None
            if permissions is not None and isinstance(response, dict):
                identifier = response.get("request_id")
                if isinstance(identifier, str):
                    enabled = permissions.owner_answers.pop(identifier, None)
                    if enabled is not None and not enabled():
                        raise asyncio.CancelledError
                    # A cancel during the native write cannot prove a prior close.
                    if permissions.tools.pop(identifier, None) is not None:
                        permission_request = identifier, response
            await super().write(data)
            if permission_request is not None and permissions is not None:
                permissions.wrote(*permission_request)
            if guidance is not None and hook_request is not None and isinstance(response, dict):
                asyncio.get_running_loop().call_soon(guidance.wrote, hook_request, response)

    # The SDK applies the stdio permission tool to its default subprocess
    # transport when a callback is registered. Preserve that public contract.
    native = (
        replace(options, permission_prompt_tool_name="stdio") if options.can_use_tool else options
    )
    transport = SessionTransport("", native)

    class SessionClient(ClaudeSDKClient):
        async def close_selected_process(self, *, interrupt: bool) -> bool:
            process = transport._process
            if process is None:
                return False
            try:
                async with asyncio.timeout(2):
                    if interrupt:
                        with suppress(ClaudeSDKError):
                            await self.interrupt()
                    await transport.end_input()
                    await process.wait()
            except TimeoutError:
                # The pinned SDK owns this subprocess; use its existing
                # bounded teardown rather than signal a rediscovered pid.
                await transport.close()
            if process.returncode is None:
                raise NativeWriterExitUnconfirmed()
            return True

        async def disconnect(self) -> None:
            process = transport._process
            try:
                # connect() can fail after spawning the CLI but before it has a
                # Query. In that case SDK disconnect() skips transport cleanup.
                if process is not None and self._query is None:
                    await transport.close()
                await super().disconnect()
            finally:
                # The SDK suppresses its final kill/wait timeout before clearing
                # its process handle. Keep the real process object through close.
                if process is not None and process.returncode is None:
                    raise NativeWriterExitUnconfirmed()

    return SessionClient(options, transport=transport)


class ClaudeSdkAdapter:
    """Access the single SDK version shipped inside Skid."""

    @staticmethod
    def session_history(thread: str, cwd: Path) -> ClaudeHistory:
        sessions = importlib.import_module("claude_agent_sdk._internal.sessions")
        files = importlib.import_module("claude_agent_sdk._internal.session_mutations")
        return ClaudeHistory(
            thread,
            cwd,
            files._find_session_file,
            sessions._build_conversation_chain,
            sessions._build_subagent_chain,
        )
