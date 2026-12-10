"""Managed Claude SDK transport, native request bindings and retained history."""

from __future__ import annotations

import asyncio
import importlib
import json
import logging
from collections import deque
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import suppress
from pathlib import Path
from typing import Any

from ._claude_guidance import ClaudeApprovalGuidance
from ._claude_history import ClaudeHistory
from ._claude_resume_dialog import ClaudeResumeDialogs
from ._review_steps import ProviderRecord
from .errors import NativeWriterExitUnconfirmed

type PermissionWrite = Callable[[str, Callable[[], None] | None], Awaitable[None]]
type PermissionHandler = Callable[[str, dict[str, Any], int, PermissionWrite], Awaitable[None]]


class ClaudePermissionRequests:
    """Own native permission replies outside the SDK's error-response retry path."""

    def __init__(self, thread: str, answer: PermissionHandler) -> None:
        self.thread = thread
        self.answer = answer
        self.system_received = 0
        self.system_projected = 0
        self.tasks: dict[str, asyncio.Task[None]] = {}

    def received(self, packet: dict[str, Any], write: PermissionWrite) -> bool:
        kind = packet.get("type")
        if kind == "system" and packet.get("session_id") == self.thread:
            self.system_received += 1
        identifier = packet.get("request_id")
        if not isinstance(identifier, str) or not identifier:
            return False
        if kind == "control_cancel_request" and (task := self.tasks.get(identifier)):
            task.cancel()
            return True
        request = packet.get("request")
        if kind != "control_request" or not isinstance(request, dict) or request.get("subtype") != "can_use_tool":
            return False
        if identifier not in self.tasks:
            task = asyncio.create_task(self.answer(identifier, packet, self.system_received, write))
            self.tasks[identifier] = task
            task.add_done_callback(lambda ended: self._done(identifier, ended))
        return True

    def _done(self, identifier: str, task: asyncio.Task[None]) -> None:
        self.tasks.pop(identifier, None)
        if not task.cancelled() and (error := task.exception()) is not None:
            logging.getLogger(__name__).warning("Claude permission reply did not settle: %s", type(error).__name__)

    async def close(self) -> None:
        tasks = tuple(self.tasks.values())
        for task in tasks:
            task.cancel()
        await asyncio.gather(*tasks, return_exceptions=True)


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
    from claude_agent_sdk._internal.transport.subprocess_cli import (
        SubprocessCLITransport,
        _LineFramer,
    )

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
                    if permissions is not None and permissions.received(packet, self.write):
                        continue
                    if guidance is not None and guidance.notes:
                        guidance.received(packet)
                    yield packet
            finally:
                if permissions is not None:
                    await permissions.close()
                if resume_dialogs:
                    await resume_dialogs.close()

        async def write(self, data: str, before_send: Callable[[], None] | None = None) -> None:
            response = None
            hook_request = None
            if (
                self.attest
                or self.advertise_dialog
                or self.configure_suggestions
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
                        hook_request = guidance.begin(response)
            if before_send is not None:
                before_send()
            await super().write(data)
            if guidance is not None and hook_request is not None and isinstance(response, dict):
                asyncio.get_running_loop().call_soon(guidance.wrote, hook_request, response)

    transport = SessionTransport("", options)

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
