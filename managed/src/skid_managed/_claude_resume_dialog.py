"""Answer Claude's native compact-on-resume question."""

from __future__ import annotations

import asyncio
import json
import logging
import math
from collections.abc import Callable
from typing import TYPE_CHECKING, Any

from ._requests import (
    Choice,
    ChoiceAnswer,
    ChoiceField,
    Display,
    Field,
    FieldsAnswer,
    Question,
    RequestClosed,
    Requester,
)

if TYPE_CHECKING:
    from .claude_sdk import PermissionWrite
    from .worker import Worker


class ClaudeResumeDialogs:
    def __init__(self, worker: Worker) -> None:
        self.worker = worker
        self.ready = asyncio.Event()
        # The CLI may redeliver an initialize-time dialog in the live stream.
        self.requests: dict[str, asyncio.Task[None]] = {}
        self._thread = ""
        self._opened: Callable[[str, bytes | None, bool], None] | None = None
        self._settled: Callable[[str, str, str], None] | None = None

    def bind_ledger(
        self,
        thread: str,
        opened: Callable[[str, bytes | None, bool], None],
        settled: Callable[[str, str, str], None],
    ) -> None:
        self._thread = thread
        self._opened, self._settled = opened, settled

    def receive(self, packet: dict[str, Any], write: PermissionWrite) -> bool:
        identifier = packet.get("request_id")
        if not isinstance(identifier, str) or not identifier:
            return False
        if packet.get("type") == "control_cancel_request" and (task := self.requests.get(identifier)):
            task.cancel()
            return True
        request = packet.get("request")
        if (
            packet.get("type") != "control_request"
            or not isinstance(request, dict)
            or request.get("subtype") != "request_user_dialog"
            or request.get("dialog_kind") != "resume_return"
        ):
            return False
        if identifier not in self.requests:
            self.requests[identifier] = asyncio.create_task(self._answer(identifier, packet, write))
        return True

    async def _answer(self, identifier: str, packet: dict[str, Any], write: PermissionWrite) -> None:
        worker = self.worker
        await self.ready.wait()
        history = worker.conversation.history
        payload = packet["request"].get("payload")

        async def respond(result: dict[str, str], before: Callable[[], None] | None = None) -> None:
            response = {"subtype": "success", "request_id": identifier, "response": result}
            await write(json.dumps({"type": "control_response", "response": response}) + "\n", before)

        if (
            not history or history.native != worker.provider.thread_id or history.native != self._thread
            or packet.get("session_id") not in (None, history.native) or not isinstance(payload, dict)
        ):
            await respond({"behavior": "cancelled"})
            return
        raw = getattr(packet, "raw", None)
        if worker.compaction_mode().effective == "off" or worker.dismissed_resume_compaction():
            if self._opened:
                self._opened(identifier, raw, False)
            await respond({"behavior": "completed", "result": "continue"})
            if self._settled:
                self._settled(identifier, "allow", "keep full history")
            return

        def count(key: str) -> int:
            value = payload.get(key)
            return max(0, int(value)) if type(value) is int or type(value) is float and math.isfinite(value) else 0

        minutes = count("sessionAgeMinutes")
        age = f"{minutes // 60}h {minutes % 60}m" if minutes >= 60 else f"{minutes}m"
        display = Display("compact before continuing", "main turn · resuming", details=f"This conversation is {age} old and uses {count('estimatedTokens'):,} tokens.")
        options = (
            Choice("compact", "compact and continue"),
            Choice("continue", "keep full history"),
            Choice("never", "don't ask again", "keep full history for this conversation"),
        )
        question = Question((Field("resume", "compact before continuing?", True, ChoiceField(
            options, multi=False, other=False, secret=False, note=False, attachments=False,
        )),))
        try:
            with worker.requests.ask(Requester("", "main turn"), display, question) as asked:
                if self._opened:
                    self._opened(asked.handle, raw, True)
                choice = ""
                try:
                    answer = (await asked.answer()).answer.body
                    assert isinstance(answer, FieldsAnswer)
                    selected = answer.values["resume"]
                    assert isinstance(selected, ChoiceAnswer)
                    key, = selected.chosen
                    await respond({"behavior": "completed", "result": key}, asked.writing)
                    asked.wrote()
                    choice = next(option.label for option in options if option.id == key)
                    if key == "never":
                        worker.dismiss_resume_compaction()
                finally:
                    if self._settled:
                        self._settled(asked.handle, "allow" if choice else "", choice)
        except RequestClosed:
            return
        except Exception as error:
            logging.getLogger(__name__).warning("Claude resume reply unconfirmed: %s", type(error).__name__)

    async def close(self) -> None:
        for task in self.requests.values():
            task.cancel()
        await asyncio.gather(*self.requests.values(), return_exceptions=True)
