"""One viewing-device handoff to a signed Codex app-server login."""

from __future__ import annotations

import asyncio
from collections.abc import Callable
from dataclasses import dataclass, field
from time import monotonic
from typing import TYPE_CHECKING, Any
from urllib.parse import parse_qs, urlsplit
from uuid import uuid4

from ._action_forms import field as action_field
from ._action_forms import form
from .errors import (
    IncompleteNativeAction,
    InvalidAgentRequest,
    ProtocolDefect,
    UnsupportedCapability,
)

if TYPE_CHECKING:
    from ._worker_codex import CodexWorker

START = "codex.mcp.oauth.start"
COMPLETE = "codex.mcp.oauth.complete"
LIFETIME = 120
_LOOPBACK = {"127.0.0.1", "::1", "localhost"}


def web_url(value: object) -> bool:
    if not isinstance(value, str) or any(ord(c) <= 32 or ord(c) == 127 for c in value):
        return False
    try:
        url = urlsplit(value)
        return bool(
            url.hostname
            and url.username is None
            and url.password is None
            and not url.fragment
            and (url.scheme == "https" or url.scheme == "http" and url.hostname in _LOOPBACK)
        )
    except ValueError:
        return False


def same_origin(observed: object, configured: str) -> bool:
    if not isinstance(observed, str):
        return False

    def origin(value: str) -> tuple[str, str | None, int]:
        parts = urlsplit(value)
        return parts.scheme, parts.hostname, parts.port or (443 if parts.scheme == "https" else 80)

    return origin(observed) == origin(configured)


@dataclass(repr=False)
class Attempt:
    thread: str
    epoch: str
    environment: str | None
    login: str
    url: str
    redirect: str
    state: str
    deadline: float
    received: asyncio.Future[bool]
    target: str = field(default_factory=lambda: str(uuid4()))
    outcome: str = "authorizing"

    def callback(self, value: object) -> str:
        if (
            not isinstance(value, str)
            or len(value) > 16_384
            or not value.isascii()
            or not web_url(value)
        ):
            raise InvalidAgentRequest("Paste the final browser address")
        try:
            expected, actual = urlsplit(self.redirect), urlsplit(value)
            query = parse_qs(actual.query, keep_blank_values=True)
            codes, errors = query.get("code", []), query.get("error", [])
            if (
                (actual.scheme, actual.hostname, actual.port, actual.path)
                == (expected.scheme, expected.hostname, expected.port, expected.path)
                and query.get("state") == [self.state]
                and (
                    len(codes) == 1
                    and codes[0]
                    and not errors
                    or len(errors) == 1
                    and errors[0]
                    and not codes
                )
            ):
                return actual.query
        except ValueError:
            pass
        raise InvalidAgentRequest("Paste the final browser address for this sign-in")


@dataclass(repr=False)
class Server:
    config: dict[str, Any]
    global_callback: tuple[str | None, int | None]
    start: str = field(default_factory=lambda: str(uuid4()))
    attempt: Attempt | None = None

    def offers(self, name: str, thread: str, epoch: str) -> list[dict[str, Any]]:
        attempt = self.attempt
        if attempt and attempt.thread == thread and attempt.epoch == epoch:
            if attempt.outcome == "authorizing" and attempt.deadline <= monotonic():
                attempt.outcome = "expired"
                attempt.url = attempt.state = attempt.redirect = ""
            if attempt.outcome in ("submitted", "authenticated", "connected"):
                return []
            if attempt.outcome == "authorizing":
                return [
                    dict(
                        operation=COMPLETE,
                        label=f"Finish signing in to {name}",
                        target=attempt.target,
                        current=attempt.url,
                        scope="Open the sign-in link, then paste the final browser address.",
                        forms=[
                            form(
                                action_field("callbackUrl", "Final browser address", required=True)
                            )
                        ],
                    )
                ]
        return [
            dict(operation=START, label=f"Sign in to {name}", target=self.start, forms=[form()])
        ]

    async def begin(
        self, worker: CodexWorker, name: str, environment: str | None, authorize: Callable[[], None]
    ) -> str:
        thread, epoch = worker.thread_id, worker.terminal.review_epoch
        self.attempt = None
        self.start = str(uuid4())
        deadline = monotonic() + LIFETIME
        reply = await worker.client.request(
            "mcpServer/oauth/login",
            {
                "threadId": thread,
                "name": name,
                "environmentId": environment,
                "timeoutSecs": LIFETIME,
            },
            on_write=authorize,
        )
        try:
            if not isinstance(reply, dict):
                raise ValueError
            login, url = reply["loginId"], reply["authorizationUrl"]
            if not isinstance(login, str) or not login or not web_url(url):
                raise ValueError
            params = parse_qs(urlsplit(url).query, keep_blank_values=True)
            (redirect,), (state,) = params["redirect_uri"], params["state"]
            endpoint = urlsplit(redirect)
            local = self.config.get("oauth") or {}
            configured_port = local.get("callback_port", self.global_callback[1])
            # A registered redirect may name a proxy on a different port from
            # the listener. Native inserts its bound port only for a portless
            # 127.0.0.1 redirect or when it generates the redirect itself.
            for configured in (local.get("callback_url"), self.global_callback[0]):
                if configured and urlsplit(configured).port and endpoint.port != configured_port:
                    raise ValueError
            if (
                not state
                or not web_url(redirect)
                or endpoint.scheme != "http"
                or endpoint.hostname not in _LOOPBACK
                or not endpoint.port
                or not endpoint.path.startswith("/")
                or endpoint.path.startswith("//")
                or endpoint.query
            ):
                raise ValueError
        except (KeyError, TypeError, ValueError):
            raise ProtocolDefect("Codex did not issue a loopback sign-in challenge") from None
        self.attempt = Attempt(
            thread,
            epoch,
            environment,
            login,
            url,
            redirect,
            state,
            deadline,
            asyncio.get_running_loop().create_future(),
        )
        return login

    async def finish(
        self, worker: CodexWorker, callback: object, authorize: Callable[[], None]
    ) -> str:
        attempt = self.attempt
        if (
            not attempt
            or attempt.thread != worker.thread_id
            or attempt.epoch != worker.terminal.review_epoch
            or monotonic() >= attempt.deadline
        ):
            raise UnsupportedCapability("Start sign-in again", reason="mcp_sign_in_expired")
        query = attempt.callback(callback)
        redirect = urlsplit(attempt.redirect)
        authorize()
        attempt.outcome = "submitted"
        attempt.url = attempt.state = attempt.redirect = ""
        try:
            if not attempt.received.done():
                # Connect directly to the issued loopback socket. No proxy, redirect,
                # browser or response body participates in the native receipt.
                try:
                    async with asyncio.timeout(3):
                        reader, writer = await asyncio.open_connection(
                            "::1" if redirect.hostname == "::1" else "127.0.0.1", redirect.port
                        )
                        try:
                            authorize()
                            if not attempt.received.done() and monotonic() < attempt.deadline:
                                writer.write(
                                    (
                                        f"GET {redirect.path}?{query} HTTP/1.1\r\n"
                                        f"Host: {redirect.netloc}\r\nConnection: close\r\n\r\n"
                                    ).encode("ascii")
                                )
                                await writer.drain()
                                await reader.read(1)
                        finally:
                            writer.close()
                            await writer.wait_closed()
                except (TimeoutError, OSError):
                    # The viewer may have reached the native listener directly.
                    pass
            try:
                async with asyncio.timeout(min(8, max(0, attempt.deadline - monotonic()))):
                    success = await asyncio.shield(attempt.received)
            except TimeoutError:
                raise IncompleteNativeAction(
                    attempt.login, partial=False, reason="Sign-in unconfirmed. Start sign-in again."
                ) from None
            if not success:
                attempt.outcome = "failed"
                raise IncompleteNativeAction(
                    attempt.login,
                    partial=False,
                    reason="Sign-in did not complete. Start sign-in again.",
                )
            attempt.outcome = "authenticated"
            return attempt.login
        finally:
            if attempt.outcome == "submitted":
                attempt.outcome = "unconfirmed"
