"""An agent can return data only for a requested turn in its own live conversation."""

from __future__ import annotations

import asyncio
import json
import secrets
import sys
from collections.abc import Awaitable, Callable
from pathlib import Path
from typing import TYPE_CHECKING, Any

from . import _pull_tools, _sent_message
from ._worktree_request import HANDOFF, STATUS
from .errors import AgentRuntimeDefect, AgentRuntimeError

if TYPE_CHECKING:
    from .worker import Worker

NAME = "t3_submit_output"
SERVER = "skid_workflow"
CLAUDE_TOOL = f"mcp__{SERVER}__{NAME}"
CLAUDE_SENT_MESSAGE = f"mcp__{SERVER}__{_sent_message.NAME}"
CLAUDE_TOOLS = (CLAUDE_TOOL, f"mcp__{SERVER}__html_render", f"mcp__{SERVER}__html_preview", f"mcp__{SERVER}__{HANDOFF}", f"mcp__{SERVER}__{STATUS}", *(f"mcp__{SERVER}__{tool}" for tool in _pull_tools.TOOLS))
MAX_CHARS = 200_000
_NOT_ASKED = "This turn was not asked for a result. Reply in your message instead."


def workflow_prompt(brief: str, schema: dict[str, Any]) -> str:
    # T3's provider-turn instructions. The app retains the authored brief separately.
    return "\n".join(
        (
            brief,
            "",
            "A program reads the result of this turn, not a person.",
            "When the work is done, call the `t3_submit_output` tool once with `json` set to JSON text matching this JSON Schema:",
            json.dumps(schema, ensure_ascii=False, separators=(",", ":")),
            "If you could not finish, still submit, with the fields that say so. A rejected submission names what did not fit: correct it and submit again.",
        )
    )


class WorkflowOutput:
    """The native transport supplies caller identity separately from the agent's JSON."""

    def __init__(self, socket: Path, worker: Worker) -> None:
        self.socket, self.worker = socket, worker
        self.key = secrets.token_hex(24)
        self.claude_calls: dict[
            str, tuple[str, str, dict, Callable[[str], Awaitable[str | None]]]
        ] = {}
        self.petitions: dict[str, str] = {}

    def server(self) -> dict[str, Any]:
        return {
            "command": sys.executable,
            "args": ["-I", "-B", "-m", "skid_managed", "--workflow-output-tool"],
            "env": {"SKID_WORKFLOW_SOCKET": str(self.socket), "SKID_WORKFLOW_CALLER": self.key},
        }

    def observe_claude(
        self, request: Any, native: str, locate: Callable[[str], Awaitable[str | None]]
    ) -> None:
        if (
            request.get("tool_name") in CLAUDE_TOOLS
            and request.get("session_id") == native
            and not request.get("agent_id")
            and isinstance(call := request.get("tool_use_id"), str)
            and isinstance(args := request.get("tool_input"), dict)
        ):
            self.claude_calls[call] = (native, request["tool_name"], args, locate)

    def finish_claude(self, request: Any) -> None:
        if request.get("tool_name") in CLAUDE_TOOLS and isinstance(
            call := request.get("tool_use_id"), str
        ):
            self.claude_calls.pop(call, None)

    async def caller_action(self, request: dict[str, Any]) -> dict[str, Any]:
        from ._worktree_request import submit

        worker = self.worker
        op, args, call = request["op"], request.get("arguments"), request.get("call")
        denied = {"error": "The calling turn could not be verified."}
        if (
            request.get("caller") != self.key
            or not isinstance(args, dict)
            or not isinstance(call, str)
            or not call
        ):
            return denied
        provider = worker.provider
        if provider.attachment_provider == "Claude":
            source = self.claude_calls.get(call)
            if not source or source[1] != f"mcp__{SERVER}__{op}" or source[2] != args:
                return denied
            native, root = source[0], await source[3](call)
        else:
            native, root = request.get("native"), request.get("root")
        history = worker.conversation.history
        if (
            not history
            or not native
            or not root
            or worker.closed.is_set()
            or worker.retiring
            or not provider.connected
            or provider.thread_id != native
            or provider.root_id != root
            or not provider.review_workspace
        ):
            return denied
        if op in _pull_tools.TOOLS:
            return _pull_tools.native_pulls(worker, op, args, root, call)
        if op in ("html_render", "html_preview"):
            from ._published_html import render
            return await render(worker, op, args, root, call)
        return submit(worker, self.socket.name, self.petitions, op, args, root, call)

    def _owed(self, native: str, root: str) -> tuple[str, str, str, str, int] | None:
        worker = self.worker
        history = worker.conversation.history
        if (
            not history
            or worker.closed.is_set()
            or not worker.provider.connected
            or worker.provider.thread_id != native
            or worker.provider.root_id != root
        ):
            return None
        # A delivered portable handoff keeps the app's original item reachable. A
        # successful fresh-context boundary forgets older output debts on both providers.
        rows = history.db.execute(
            """SELECT a.action,a.turn,a.item,w.schema_json,a.session,w.ending,w.value_json,
                      m.sequence > coalesce((SELECT max(sequence) FROM messages WHERE kind='sessionBoundary'),0)
                      AND (a.session=? OR EXISTS(
                          SELECT 1 FROM handoffs WHERE destination=? AND delivered=1 AND through>=m.sequence))
               FROM workflow_outputs w JOIN authored a USING(action)
               JOIN messages m ON m.session=a.session AND m.turn=a.turn AND m.item=a.item AND m.role='user'
               ORDER BY (a.session=? AND a.turn=?) DESC,a.rowid DESC LIMIT 2""",
            (history.session, history.session, history.session, root),
        ).fetchall()
        if not rows:
            return None
        action, turn, item, schema, session, ending, value, reachable = rows[0]
        if not reachable:
            return None
        if session == history.session and turn == root:
            if (len(rows) > 1 and rows[1][1] == root and rows[1][4] == session) or ending in (
                "interrupted",
                "failed",
            ):
                return None
        elif ending != "completed" or value is not None:
            return None
        return action, turn, item, schema, session

    async def submit(self, request: dict[str, Any]) -> dict[str, str]:
        if request.get("caller") != self.key:
            return {"error": _NOT_ASKED}
        value, call = request.get("json"), request.get("call")
        if not isinstance(value, str) or not isinstance(call, str) or not call:
            return {"error": _NOT_ASKED}
        history = self.worker.conversation.history
        if not history or self.worker.closed.is_set():
            return {"error": _NOT_ASKED}
        provider = self.worker.provider.attachment_provider
        if provider == "Claude":
            source = self.claude_calls.get(call)
            if source is None:
                # A retried native tool call can replay its original receipt after its hook ended.
                prior = history.db.execute(
                    "SELECT action FROM workflow_output_calls WHERE session=? AND call_id=? LIMIT 2",
                    (history.session, call),
                ).fetchall()
                return {"runId": prior[0][0]} if len(prior) == 1 else {"error": _NOT_ASKED}
            if source[1] != CLAUDE_TOOL or source[2].get("json") != value:
                return {"error": _NOT_ASKED}
            native, root = source[0], await source[3](call)
        elif provider == "Codex":
            native, root = request.get("native"), request.get("root")
        else:
            return {"error": _NOT_ASKED}
        if not native or not root:
            return {"error": _NOT_ASKED}
        previous = history.db.execute(
            "SELECT action FROM workflow_output_calls WHERE session=? AND turn=? AND call_id=?",
            (history.session, root, call),
        ).fetchone()
        if previous:
            return {"runId": previous[0]}
        if (entry := self._owed(native, root)) is None:
            return {"error": _NOT_ASKED}
        action, turn, item, schema, session = entry
        if session == history.session and turn != root:
            # Native rollback may have removed what an otherwise valid app receipt remembers.
            try:
                position = await self.worker.provider.delivery_position(action, None, turn)
            except (AgentRuntimeError, AgentRuntimeDefect, OSError):
                return {"error": _NOT_ASKED}
            if position != (turn, item):
                return {"error": _NOT_ASKED}
        libexec = Path(sys.executable).parent.parent / "libexec"
        proc = await asyncio.create_subprocess_exec(
            libexec / "skid-workflow-node",
            libexec / "skid-workflow.mjs",
            "--check-output",
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.DEVNULL,
        )
        try:
            out, _ = await proc.communicate(
                json.dumps({"schema": json.loads(schema), "json": value}).encode()
            )
        finally:
            if proc.returncode is None:
                proc.kill()
                await proc.wait()
        if proc.returncode:
            return {"error": "The workflow result could not be validated."}
        checked = json.loads(out)
        if "error" in checked:
            return {"error": checked["error"]}
        # The worker may have switched conversations or stopped while the schema was checked.
        with history.db:
            prior = history.db.execute(
                "SELECT action FROM workflow_output_calls WHERE session=? AND turn=? AND call_id=?",
                (history.session, root, call),
            ).fetchone()
            if prior:
                return {"runId": prior[0]}
            if self._owed(native, root) != entry:
                return {"error": _NOT_ASKED}
            history.db.execute(
                "INSERT INTO workflow_output_calls VALUES(?,?,?,?)",
                (history.session, root, call, action),
            )
            history.db.execute(
                "UPDATE workflow_outputs SET value_json=? WHERE action=?", (checked["json"], action)
            )
        return {"runId": action}
