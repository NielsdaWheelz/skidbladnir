"""An ACP stdio connection. See T3 effect-acp's client.ts, protocol.ts and _internal/stdio.ts."""

from __future__ import annotations

import asyncio
import json
import uuid
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager
from typing import Any

from ._process import ManagedProcess
from .errors import ProtocolDefect

_SIGN_IN_PREFIXES = (
    b"Open the following link to authenticate the ACP server:",
    b"Open this URL in your browser:",
)
_STDERR_PREFIXES = tuple(b"\n" + prefix for prefix in _SIGN_IN_PREFIXES)
_STDERR_OVERLAP = max(map(len, _STDERR_PREFIXES)) - 1


class AcpResponseError(Exception):
    """The agent returned a JSON-RPC error for this exact outbound request."""

    def __init__(self, request_id: int, code: int) -> None:
        super().__init__(f"ACP request {request_id} returned error {code}")
        self.request_id = request_id
        self.code = code


class AcpSignInRequired(ProtocolDefect):
    """A stock CLI wrote its sign-in instruction instead of serving ACP."""


class AcpRequest:
    """A server request on one connection; a successful reply awaits the pipe write."""

    def __init__(
        self,
        connection: AcpConnection,
        native_id: int | str,
        method: str,
        params: dict[str, Any],
        raw: bytes,
        *,
        repeated: bool,
    ) -> None:
        self._connection = connection
        self.id = native_id
        self.method = method
        self.params = params
        self.raw = raw
        self.repeated = repeated
        # Native string "1" and number 1 are distinct, including in durable UI receipts.
        self.key = connection.visit + ":" + json.dumps(native_id, ensure_ascii=True)
        self._reply_started = False
        self.cancelled = False
        self._on_cancel: Callable[[], None] | None = None

    def on_cancel(self, callback: Callable[[], None] | None) -> None:
        self._on_cancel = callback
        if callback is not None and self.cancelled:
            callback()

    def cancel(self) -> None:
        if not self._reply_started:
            self.cancelled = True
            if self._on_cancel is not None:
                self._on_cancel()

    async def respond(
        self, result: dict[str, Any], *, before_send: Callable[[], None] | None = None,
    ) -> None:
        await self._reply({"result": result}, before_send)

    async def reject(self, code: int, message: str) -> None:
        await self._reply({"error": {"code": code, "message": message}})

    async def _reply(self, body: dict[str, Any], before_send: Callable[[], None] | None = None) -> None:
        def begin() -> None:
            if self._reply_started:
                raise ProtocolDefect("The ACP request was already answered")
            if before_send is not None:
                before_send()
            self._reply_started = True

        await self._connection._reply(self, body, begin)


class AcpConnection:
    """Own the child's stdin, stdout, pending RPCs and asynchronous server callbacks.

    Notifications are delivered synchronously in stdout order. A waiting permission
    callback therefore cannot block a notification or a response to a client RPC.
    """

    def __init__(self, process: ManagedProcess) -> None:
        self._process = process
        self.failure: ProtocolDefect | None = None
        self.visit = str(uuid.uuid4())
        self.closed = asyncio.Event()
        self._next_id = 0
        self._outbound: dict[
            int, tuple[asyncio.Future[dict[str, Any]], Callable[[bytes], None] | None]
        ] = {}
        self._inbound: dict[int | str, AcpRequest] = {}
        self._seen: set[int | str] = set()
        self._handlers: set[asyncio.Task[None]] = set()
        self._writer = asyncio.Lock()
        self._stderr_tail = b"\n"
        self._reader: asyncio.Task[None] | None = None
        self._shutdown: asyncio.Task[None] | None = None

    @property
    def has_pending_requests(self) -> bool:
        return bool(self._inbound)

    def cancel_other_permissions(self, request: AcpRequest) -> None:
        session = request.params.get("sessionId")
        for pending in self._inbound.values():
            if (pending is not request and pending.method == "session/request_permission"
                    and pending.params.get("sessionId") == session):
                pending.cancel()

    @asynccontextmanager
    async def listen(
        self,
        *,
        on_notification: Callable[[str, dict[str, Any], bytes], None],
        on_request: Callable[[AcpRequest], Awaitable[None]],
    ) -> AsyncIterator[None]:
        if self._reader is not None or self.closed.is_set():
            raise RuntimeError("The ACP connection was already started or closed")
        self._reader = asyncio.create_task(self._read(on_notification, on_request))
        try:
            with self._process.observe_stderr(self._on_stderr):
                yield
        finally:
            await self.close()

    def _on_stderr(self, chunk: bytes) -> None:
        # Preserve only the overlap a line prefix can span across two pipe reads.
        data = self._stderr_tail + chunk
        if any(prefix in data for prefix in _STDERR_PREFIXES):
            self._stop(AcpSignInRequired("The ACP agent requires sign-in"))
        self._stderr_tail = data[-_STDERR_OVERLAP:]

    async def request(
        self,
        method: str,
        params: dict[str, Any],
        *,
        on_id: Callable[[int], None] | None = None,
        on_reply: Callable[[bytes], None] | None = None,
    ) -> tuple[int, dict[str, Any]]:
        if self.failure is not None:
            raise self.failure
        if self._reader is None:
            raise ProtocolDefect("The ACP connection is unavailable")
        self._next_id += 1
        native_id = self._next_id
        result: asyncio.Future[dict[str, Any]] = asyncio.get_running_loop().create_future()
        self._outbound[native_id] = (result, on_reply)
        try:
            if on_id is not None:
                try:
                    on_id(native_id)
                except Exception:
                    del self._outbound[native_id]
                    raise
            await self._write({"id": native_id, "method": method, "params": params})
            return native_id, await result
        finally:
            # A cancelled caller may already have dispatched. Keep its slot until
            # the one matching reply arrives; never deliver it to a later caller.
            if not result.done():
                result.cancel()
            elif not result.cancelled():
                result.exception()

    async def notify(
        self, method: str, params: dict[str, Any], *, before_send: Callable[[], None] | None = None,
    ) -> None:
        await self._write({"method": method, "params": params}, before_send)

    async def _write(self, message: dict[str, Any], before_send: Callable[[], None] | None = None) -> None:
        frame = (
            json.dumps(
                {"jsonrpc": "2.0", **message}, separators=(",", ":"), allow_nan=False
            ).encode()
            + b"\n"
        )
        async with self._writer:
            if self.failure is not None:
                raise self.failure
            if self._reader is None:
                raise ProtocolDefect("The ACP connection is unavailable")
            if before_send is not None:
                before_send()
            try:
                await self._process.send(frame)
            except (OSError, RuntimeError) as exc:
                self._stop(ProtocolDefect("The ACP pipe write failed"))
                raise ProtocolDefect("The ACP pipe write failed") from exc

    async def _reply(self, request: AcpRequest, body: dict[str, Any], begin: Callable[[], None]) -> None:
        if self._inbound.get(request.id) is not request:
            raise ProtocolDefect("The ACP request is no longer outstanding")
        await self._write({"id": request.id, **body}, begin)
        self._inbound.pop(request.id, None)

    async def _read(
        self,
        notify: Callable[[str, dict[str, Any], bytes], None],
        handle: Callable[[AcpRequest], Awaitable[None]],
    ) -> None:
        try:
            while True:
                line = await self._process.stdout.readline()
                if not line:
                    raise ProtocolDefect("The agent closed its ACP output")
                if self.closed.is_set():
                    continue  # Drain stdout through the child's exact exit after retirement.
                if line.startswith(_SIGN_IN_PREFIXES):
                    raise AcpSignInRequired("The ACP agent requires sign-in")
                if line.strip():
                    self._receive(json.loads(line.decode("utf-8")), line, notify, handle)
        except ProtocolDefect as exc:
            self._stop(exc)
        except Exception:
            # Provider bytes, including authentication URLs, do not belong in errors.
            self._stop(ProtocolDefect("Invalid ACP stdout frame or notification"))

    def _receive(
        self,
        message: dict[str, Any],
        raw: bytes,
        notify: Callable[[str, dict[str, Any], bytes], None],
        handle: Callable[[AcpRequest], Awaitable[None]],
    ) -> None:
        if not isinstance(message, dict) or message.get("jsonrpc") != "2.0":
            raise ProtocolDefect("Invalid ACP JSON-RPC frame")
        native_id = message.get("id")
        if "method" in message:
            method, params = message["method"], message.get("params", {})
            if (
                not isinstance(method, str)
                or not isinstance(params, dict)
                or "result" in message
                or "error" in message
            ):
                raise ProtocolDefect("Invalid ACP request or notification")
            if "id" not in message:
                if method == "$/cancel_request":
                    ident = params.get("requestId")
                    if type(ident) in (str, int) and (pending := self._inbound.get(ident)):
                        pending.cancel()
                else:
                    notify(method, params, raw)
                return
            if (
                not isinstance(native_id, (str, int))
                or isinstance(native_id, bool)
                or native_id in self._inbound
            ):
                raise ProtocolDefect("Invalid or repeated ACP server request id")
            request = AcpRequest(self, native_id, method, params, raw, repeated=native_id in self._seen)
            self._seen.add(native_id)
            self._inbound[native_id] = request
            task = asyncio.create_task(self._handle(request, handle))
            self._handlers.add(task)
            task.add_done_callback(self._handlers.discard)
            return

        if (
            type(native_id) is not int
            or native_id not in self._outbound
            or ("result" in message) == ("error" in message)
        ):
            raise ProtocolDefect("Unmatched ACP response")
        if "error" in message:
            error = message["error"]
            if not isinstance(error, dict) or type(error.get("code")) is not int:
                raise ProtocolDefect("Invalid ACP error response")
        elif not isinstance(message["result"], dict):
            raise ProtocolDefect("Invalid ACP result")
        future, on_reply = self._outbound[native_id]
        # Close the caller's native event interval before reading another line.
        if not future.cancelled() and on_reply is not None:
            on_reply(raw)
        del self._outbound[native_id]
        if future.cancelled():
            return
        if "error" in message:
            future.set_exception(AcpResponseError(native_id, message["error"]["code"]))
        else:
            future.set_result(message["result"])

    async def _handle(
        self, request: AcpRequest, handle: Callable[[AcpRequest], Awaitable[None]]
    ) -> None:
        try:
            await handle(request)
            if self._inbound.get(request.id) is request:
                raise ProtocolDefect("The ACP request handler returned without a response")
        except Exception:
            self._stop(ProtocolDefect("The ACP request handler failed"))

    def _stop(self, error: ProtocolDefect, *, finish_input: bool = False) -> None:
        if self._shutdown is not None:
            return
        self.failure = error
        self.closed.set()
        for future, _ in self._outbound.values():
            if not future.done():
                future.set_exception(error)
        self._outbound.clear()
        self._shutdown = asyncio.create_task(self._release(finish_input))

    async def _release(self, finish_input: bool) -> None:
        tasks = list(self._handlers)
        for task in tasks:
            task.cancel()
        try:
            if finish_input:
                try:
                    await self._process.finish_input()
                except (OSError, ProtocolDefect):
                    await self._process.close()
                    raise
            else:
                if self._reader is not None:
                    self._reader.cancel()
                await self._process.close()
        finally:
            if self._reader is not None:
                self._reader.cancel()
                tasks.append(self._reader)
            await asyncio.gather(*tasks, return_exceptions=True)
            self._inbound.clear()

    async def finish(self) -> None:
        if self.closed.is_set() or self._inbound or self._outbound:
            raise ProtocolDefect("The ACP connection cannot be retired")
        self._stop(ProtocolDefect("The ACP session retired"), finish_input=True)
        await self.close()

    async def close(self) -> None:
        self._stop(ProtocolDefect("The ACP connection was closed"))
        assert self._shutdown is not None
        await asyncio.shield(self._shutdown)
