"""Run a stock subscriber conversation through the release-owned T3 ACP bridge."""
from __future__ import annotations

import asyncio
import hashlib
import json
import sys
from collections.abc import AsyncIterator, Callable, Mapping
from contextlib import asynccontextmanager
from pathlib import Path
from typing import Any

from ._input_attachments import ComposedInput, Input
from ._limits import _MAX_FINAL_TEXT_BYTES
from ._process import ManagedProcess, ProcessLimits
from ._review_items import block
from ._session_interaction import SessionInteraction
from .errors import LaunchRefused, ProtocolDefect, UnsupportedCapability
from .worker import Outcome


class AntigravityWorker:
    """The live ACP connection owns pending decisions even when every viewer leaves."""

    attachment_provider = "Antigravity"
    attachment_types: tuple[str, ...] = ()
    attention = None
    can_steer = False
    blocking_question = False
    prompt_suggestion = None
    root_id = None  # ACP permissions need no inferred native root.

    def __init__(
        self, process: ManagedProcess, session: SessionInteraction, cwd: Path, opened: dict[str, Any]
    ) -> None:
        self.process = process
        self.session = session
        self.review_workspace = str(cwd)
        self.thread_id: str = opened["thread"]
        self.model: str = opened.get("model") or ""
        self.effort: str = opened.get("effort") or ""
        self._action: str | None = None
        self._events: asyncio.Queue[dict[str, Any]] = asyncio.Queue(maxsize=8)
        self._answers: dict[str, asyncio.Task[None]] = {}
        self._unknown = False
        self._last_result: tuple[str, str, Outcome] | None = None
        self.permits: Callable[[str], bool] = lambda _operation: False

    @property
    def connected(self) -> bool:
        return not self._unknown and self.process.returncode is None

    def busy(self) -> bool:
        return self._action is not None or bool(self._answers)

    def input_blocked(self) -> bool:
        return not self.connected

    def qualification_settings(self) -> dict[str, object]:
        return {"model": self.model, "effort": self.effort, "model_provider": "oauth-personal"}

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
        if isinstance(prompt, ComposedInput) and (prompt.attachments or prompt.has_files or prompt.additional_context):
            raise UnsupportedCapability("Antigravity attachment delivery is unqualified")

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
        return not self.busy()

    async def run(self, text: Input, admitted: Callable[[str, str], None], action: str) -> Outcome:
        if self.busy() or not self.connected:
            return Outcome("failed", "busy" if self.busy() else "unavailable")
        self.validate_input(text, "send")
        text = text.text if isinstance(text, ComposedInput) else text
        self._action = action
        item = ""
        item_text = ""
        try:
            await _send(self.process, {"op": "prompt", "action": action, "text": text})
            while True:
                event = await self._events.get()
                kind = event["event"]
                if kind == "text":
                    if item != event["item"]:
                        item, item_text = event["item"], ""
                    item_text += event["text"]
                    self.session.review_view.observe(
                        block("antigravity", self.thread_id, event["prompt"], item, "assistant", None, item_text),
                        retain=True, rendered=True,
                    )
                elif kind == "finished" and event.get("thread") == self.thread_id:
                    # The provider's response to this exact wire request proves
                    # acceptance. Its connection-scoped address cannot resume or stop a later turn.
                    wire = event["prompt"]
                    if event["stopReason"] != "end_turn" or not event.get("item"):
                        return Outcome("unknown", "provider_outcome_unconfirmed")
                    result = Outcome("answered", answer=event["text"])
                    self._last_result = action, wire, result
                    admitted(wire, wire)
                    self.session.review_view.observe(
                        block("antigravity", self.thread_id, wire, event["item"], "assistant",
                              hashlib.sha256(event["text"].encode()).hexdigest(), event["text"]),
                        retain=True, rendered=True,
                    )
                    return result
                elif kind == "failed" and event.get("thread") == self.thread_id:
                    wire = event["prompt"]
                    result = Outcome("failed", "provider_error")
                    self._last_result = action, wire, result
                    admitted(wire, wire)
                    return result
                elif kind == "refused":
                    return Outcome("failed", "provider_refused")
                else:
                    self._unknown = True
                    return Outcome("unknown", "provider_lost")
        except (ProtocolDefect, OSError, RuntimeError, ValueError, KeyError):
            self._unknown = True
            return Outcome("unknown", "provider_lost")
        finally:
            self._action = None

    async def receive(self) -> None:
        try:
            while True:
                event = await _event(self.process)
                kind = event["event"]
                if kind == "permission" and event.get("thread") == self.thread_id:
                    key = event["request"]
                    if key in self._answers:
                        raise ProtocolDefect("Antigravity repeated an outstanding request")
                    self._answers[key] = asyncio.create_task(self._answer(event))
                elif kind == "answer_written" and event["request"] in self._answers:
                    self._answers.pop(event["request"])
                    self.session.answer_submitted(event["request"])
                elif self._action and event.get("action") == self._action:
                    await self._events.put(event)
                else:
                    raise ProtocolDefect("Antigravity reported an unrelated connection event")
        except (ProtocolDefect, OSError, RuntimeError, ValueError, KeyError):
            self._unknown = True
            if self._action:
                await self._events.put({"event": "disconnected"})
            self.session.changed()
        finally:
            for task in self._answers.values():
                task.cancel()
            await asyncio.gather(*self._answers.values(), return_exceptions=True)
            self._answers.clear()

    async def _answer(self, event: dict[str, Any]) -> None:
        options = event["options"]
        choices = tuple(option["optionId"] for option in options)
        labels = " · ".join(f"{o['optionId']} ({o['name']})" for o in options)
        try:
            choice, _ = await self.session.ask(
                "approval", event["tool"], labels, choices.__contains__,
                operation="request.answer", request_id=event["request"], choices=choices,
            )
            await _send(self.process, {
                "op": "answer", "request": event["request"], "choice": choice,
            })
        except (OSError, RuntimeError):
            self._unknown = True
            await self.process.close()


async def _send(process: ManagedProcess, value: Mapping[str, object]) -> None:
    await process.send(json.dumps(value, separators=(",", ":")).encode() + b"\n")


async def _event(process: ManagedProcess) -> dict[str, Any]:
    raw = await process.stdout.readline()
    if not raw:
        raise ProtocolDefect("The Antigravity bridge closed its connection")
    value = json.loads(raw)
    if not isinstance(value, dict) or not isinstance(value.get("event"), str):
        raise ProtocolDefect("Invalid Antigravity bridge event")
    return value


@asynccontextmanager
async def open_antigravity(
    executable: Path,
    cwd: Path,
    session: SessionInteraction,
    *,
    home: Path,
    expected_account: str,
    executable_sha256: str,
    tier: str,
    grant: str,
    model: str | None = None,
    effort: str | None = None,
    resume: str | None = None,
) -> AsyncIterator[AntigravityWorker]:
    libexec = Path(sys.executable).resolve().parent.parent / "libexec"
    process = await ManagedProcess.spawn(
        (str(libexec / "skid-workflow-node"), str(libexec / "skid-agy.mjs")),
        cwd=cwd, environment={"HOME": str(home), "PATH": "/usr/bin:/bin", "LANG": "C.UTF-8"},
        limits=ProcessLimits(max_stderr_bytes=64 << 10, termination_grace_seconds=2.0),
        stdout_line_limit=6 * _MAX_FINAL_TEXT_BYTES + 4096,
    )
    try:
        await _send(process, {
            "op": "open", "cwd": str(cwd), "home": str(home), "executable": str(executable),
            "sha256": executable_sha256, "expectedAccount": expected_account,
            "tier": tier, "billing": "included", "grant": grant,
            "model": model, "effort": effort, "resume": resume,
        })
        opened = await _event(process)
        if opened.get("event") != "opened" or not opened.get("thread"):
            raise LaunchRefused(opened.get("reason") or "antigravity_open_unverified")
        if resume and opened["thread"] != resume:
            raise ProtocolDefect("Antigravity resumed a different conversation")
        if session.bind_native_view:
            session.bind_native_view(opened["thread"])
        provider = AntigravityWorker(process, session, cwd, opened)
        reader = asyncio.create_task(provider.receive())
        try:
            yield provider
        finally:
            reader.cancel()
            await asyncio.gather(reader, return_exceptions=True)
    finally:
        try:
            if process.returncode is None:
                await _send(process, {"op": "close"})
                async with asyncio.timeout(4):
                    await process.wait()
        except (OSError, RuntimeError, TimeoutError):
            pass
        finally:
            await process.close()
