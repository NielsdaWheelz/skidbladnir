"""MCP sign-in attempts are owned by one live Claude query and its named server."""

from __future__ import annotations

import asyncio
import hashlib
import json
import re
from dataclasses import dataclass, field
from typing import TYPE_CHECKING, Any
from urllib.parse import parse_qs, urlsplit
from uuid import uuid4

from ._action_forms import field as action_field
from ._action_forms import form
from .errors import (
    AgentRuntimeError,
    IncompleteNativeAction,
    InvalidAgentRequest,
    ProtocolDefect,
    UnsupportedCapability,
)

if TYPE_CHECKING:
    from ._worker_claude import ClaudeWorker

START = "claude.mcp.oauth.start"
COMPLETE = "claude.mcp.oauth.complete"
VERSIONS = {"2.1.334", "2.1.335"}


@dataclass(frozen=True)
class Challenge:
    target: str
    url: str
    state: str | None


@dataclass
class Server:
    configuration: str
    status: str
    start: str = field(default_factory=lambda: str(uuid4()))
    challenge: Challenge | None = None


@dataclass
class SignIns:
    thread: str = ""
    observed: bool = False
    pending: bool = False
    servers: dict[str, Server] = field(default_factory=dict)

    async def refresh(self, worker: ClaudeWorker, *, observing: bool = False) -> str:
        # Claude can report the same name in two scopes. Its request accepts
        # only a name, so neither row is actionable when that is ambiguous.
        from ._claude_controls import _request, _rows

        thread, query, previous = worker.thread_id, worker.client._query, self.servers
        identifier, result = await _request(worker, "mcp_status")
        if worker.thread_id != thread or worker.client._query is not query or not worker.connected:
            raise UnsupportedCapability("The selected Claude session changed")
        if observing and (worker.claude_controls.lock.locked() or self.servers is not previous):
            # An action owns a newer observation. A slow idle read must neither
            # block an unrelated input nor replace that action's challenge.
            return ""
        rows = _rows(result, "mcpServers")
        names = [row.get("name") for row in rows]
        updated = {}
        pending = False
        for row in rows:
            name, scope, status = row.get("name"), row.get("scope"), row.get("status")
            if not isinstance(name, str) or not name or not isinstance(status, str):
                raise ProtocolDefect("Claude did not identify its MCP server")
            if name != name.strip() or len(name) > 256:
                continue
            if status == "connected":
                worker.terminal.mcp_sign_in_notices.discard((thread, name))
            if scope == "claudeai" or names.count(name) != 1:
                continue
            pending |= status == "pending"
            # A same-name replacement must not inherit an open challenge.
            configuration = hashlib.sha256(
                json.dumps([scope, row.get("config")], sort_keys=True).encode()
            ).hexdigest()
            old = self.servers.get(name) if self.thread == thread else None
            if old is None or old.configuration != configuration:
                if status != "needs-auth":
                    continue
                old = Server(configuration, status)
            elif (
                old.status != "needs-auth"
                and status == "needs-auth"
                and (old.status == "connected" or old.challenge is None)
            ):
                old = Server(configuration, status)
            old.status = status
            updated[name] = old
        self.thread, self.servers, self.pending, self.observed = thread, updated, pending, True
        return identifier

    async def discover(self, worker: ClaudeWorker, *, announce: bool = False) -> None:
        from ._claude_controls import _info

        if (
            worker.claude_controls.lock.locked()
            or _info(worker).get("claude_code_version") not in VERSIONS
        ):
            return
        try:
            async with asyncio.timeout(2):
                if not await self.refresh(worker, observing=True):
                    return
                self.servers = {
                    name: server
                    for name, server in self.servers.items()
                    if server.status == "needs-auth" or server.challenge
                }
        except (TimeoutError, AgentRuntimeError, ProtocolDefect):
            # Each action rechecks status. Keep a previously observed challenge
            # reachable across a transient read failure.
            self.pending = True
            return
        if announce:
            for name, server in self.servers.items():
                key = (worker.thread_id, name)
                if server.status == "needs-auth" and key not in worker.terminal.mcp_sign_in_notices:
                    worker._show_output(f"MCP server {name} needs a sign-in.")
                    worker.terminal.mcp_sign_in_notices.add(key)

    def offers(self, thread: str) -> list[dict[str, Any]]:
        if self.thread != thread or not self.observed:
            return []
        actions = []
        for name, server in sorted(self.servers.items()):
            if server.status == "needs-auth":
                actions.append(
                    {
                        "operation": START,
                        "label": f"Sign in to {name}",
                        "target": server.start,
                        "forms": [form()],
                    }
                )
            if server.challenge:
                actions.append(
                    {
                        "operation": COMPLETE,
                        "label": f"Finish signing in to {name}",
                        "target": server.challenge.target,
                        "current": server.challenge.url,
                        "scope": "Open the sign-in link, then paste the final address from your browser.",
                        "forms": [
                            form(
                                action_field("callbackUrl", "Final browser address", required=True)
                            )
                        ],
                    }
                )
        return actions

    async def apply(
        self, worker: ClaudeWorker, operation: str, target: str, arguments: dict[str, Any]
    ) -> str:
        from ._claude_controls import _request

        query = worker.client._query
        identifier = await self.refresh(worker)
        if not worker.connected or not worker.permits(operation):
            raise UnsupportedCapability("The selected Claude session changed")
        entry = next(
            (
                (name, server)
                for name, server in self.servers.items()
                if (
                    target == server.start
                    if operation == START
                    else server.challenge is not None and target == server.challenge.target
                )
            ),
            None,
        )
        if entry is None:
            raise UnsupportedCapability("The selected MCP sign-in changed")
        name, server = entry
        if operation == START:
            if arguments:
                raise InvalidAgentRequest("MCP sign-in start takes no arguments")
            if server.status == "connected":
                return identifier
            if server.status != "needs-auth":
                raise UnsupportedCapability("This MCP server no longer needs a sign-in")
            # Starting again replaces Claude's PKCE state even if its reply is lost.
            server.challenge = None
            identifier, reply = await _request(worker, "mcp_authenticate", serverName=name)
            if reply.get("requiresUserAction") is True:
                url = reply.get("authUrl")
                if not isinstance(url, str) or not _web_address(url):
                    raise ProtocolDefect("Claude did not return a sign-in address")
                state = reply.get("state")
                server.challenge = Challenge(
                    identifier, url, state if isinstance(state, str) else None
                )
            else:
                try:
                    await self.refresh(worker)
                    if self.servers.get(name) is server and server.status == "connected":
                        return identifier
                except (AgentRuntimeError, TimeoutError, ProtocolDefect):
                    pass
                raise IncompleteNativeAction(
                    identifier,
                    partial=False,
                    reason="Claude acknowledged the sign-in but has not confirmed the connection.",
                )
            return identifier

        value = arguments.get("callbackUrl")
        if (
            arguments.keys() != {"callbackUrl"}
            or not isinstance(value, str)
            or not 1 <= len(value.strip()) <= 16_384
        ):
            raise InvalidAgentRequest("Expected the final browser address")
        # A local browser can finish on Claude's own callback listener.
        if server.status == "connected":
            del self.servers[name]
            return identifier
        if server.challenge is None:
            raise UnsupportedCapability("Start MCP sign-in again", reason="mcp_sign_in_expired")
        callback = _callback(server.challenge, value.strip())
        try:
            identifier, _ = await _request(
                worker, "mcp_oauth_callback_url", serverName=name, callbackUrl=callback
            )
        except UnsupportedCapability as error:
            if error.reason == "mcp_sign_in_inactive":
                # The local listener may have accepted this attempt between our
                # status check and paste. Only the same query/server can confirm it.
                server.challenge = None
                identifier = await self.refresh(worker)
                if (
                    worker.client._query is query
                    and self.servers.get(name) is server
                    and server.status == "connected"
                ):
                    return identifier
                raise UnsupportedCapability(
                    "Start MCP sign-in again", reason="mcp_sign_in_expired"
                ) from None
            if error.reason in ("mcp_sign_in_cancelled", "mcp_sign_in_expired"):
                server.challenge = None
            raise
        server.challenge = None
        try:
            await _request(worker, "mcp_reconnect", serverName=name)
            await self.refresh(worker)
            if self.servers.get(name) is not server or server.status != "connected":
                raise ProtocolDefect("Claude did not confirm the MCP connection")
        except (AgentRuntimeError, TimeoutError, ProtocolDefect):
            raise IncompleteNativeAction(
                identifier,
                partial=True,
                reason="Claude accepted the sign-in but could not confirm the MCP connection. Restart the agent session.",
            ) from None
        return identifier


def _web_address(url: str) -> bool:
    try:
        parts = urlsplit(url)
        return bool(
            parts.scheme in {"http", "https"}
            and parts.hostname
            and parts.username is None
            and parts.password is None
            and not any(ord(c) < 32 or ord(c) == 127 for c in url)
        )
    except ValueError:
        return False


def _callback(challenge: Challenge, value: str) -> str:
    # Some providers wrap authorization in an opaque URL. Compare the fields
    # Claude exposes, then let its session-bound callback handler validate the rest.
    try:
        auth = parse_qs(urlsplit(challenge.url).query)
        (redirect,) = auth.get("redirect_uri", [None])
        expected = urlsplit(redirect) if redirect else None
        state = challenge.state
        if not state:
            (state,) = auth.get("state", [None])
        if not re.match(r"^[a-z][a-z\d+.-]*://", value, re.IGNORECASE):
            value = (expected.scheme if expected else "http") + "://" + value
        actual = urlsplit(value)
        if (
            not actual.hostname
            or actual.username is not None
            or actual.password is not None
            or any(ord(c) < 32 or ord(c) == 127 for c in value)
        ):
            raise ValueError
        if expected:

            def endpoint(parts):
                defaults = {"http": 80, "https": 443}
                return (
                    parts.scheme,
                    parts.hostname,
                    parts.port or defaults.get(parts.scheme),
                    parts.path or "/",
                )

            if endpoint(actual) != endpoint(expected) or actual.fragment:
                raise ValueError
        params = parse_qs(actual.query, keep_blank_values=True)
        if state and params.get("state") != [state]:
            raise ValueError
        if expected or state:
            code, error = params.get("code", []), params.get("error", [])
            if not (
                (len(code) == 1 and code[0] and not error)
                or (len(error) == 1 and error[0] and not code)
            ):
                raise ValueError
    except (TypeError, ValueError):
        raise InvalidAgentRequest("Paste the final browser address for this MCP sign-in") from None
    return value
