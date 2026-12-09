"""Handle Claude's native resume question, which the pinned Python SDK cannot express."""

from __future__ import annotations

import asyncio
import json
import logging
import math
import sqlite3
from collections.abc import Awaitable, Callable
from typing import TYPE_CHECKING, Any

if TYPE_CHECKING:
    from .worker import Worker


class ClaudeResumeDialogs:
    def __init__(self, worker: Worker) -> None:
        self.worker = worker
        self.ready = asyncio.Event()
        # The CLI may redeliver an initialize-time dialog in the live stream.
        self.requests: dict[str, asyncio.Task[None]] = {}
        self.writing: set[str] = set()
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

    def receive(
        self,
        packet: dict[str, Any],
        write: Callable[[str], Awaitable[None]],
    ) -> bool:
        identifier = packet.get("request_id")
        if not isinstance(identifier, str) or not identifier:
            return False
        if packet.get("type") == "control_cancel_request":
            if identifier not in self.writing and (task := self.requests.get(identifier)):
                task.cancel()
            return False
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

    async def _answer(
        self,
        identifier: str,
        packet: dict[str, Any],
        write: Callable[[str], Awaitable[None]],
    ) -> None:
        worker = self.worker
        behavior, choice = "", ""
        try:
            try:
                result, choice = await self._choice(identifier, packet)
            except (OSError, ValueError, sqlite3.Error) as error:
                logging.getLogger(__name__).warning(
                    "resume choice unavailable: %s", type(error).__name__
                )
                result, choice = {"behavior": "cancelled"}, ""
            # A crossing cancel cannot prove that a write already in progress was withdrawn.
            self.writing.add(identifier)
            response = {"subtype": "success", "request_id": identifier, "response": result}
            await write(json.dumps({"type": "control_response", "response": response}) + "\n")
            if result["behavior"] == "completed":
                behavior = "allow"
            if choice and result["behavior"] == "completed":
                worker.session.answer_submitted(identifier)
                if result["result"] == "never":
                    worker.dismiss_resume_compaction()
            elif choice:
                worker.session.answer_closed(identifier)
        except Exception as error:
            # Native delivery may have succeeded. Neither retry nor terminate the shared reader.
            logging.getLogger(__name__).warning(
                "resume answer unconfirmed: %s", type(error).__name__
            )
        finally:
            if self._settled:
                self._settled(identifier, behavior, choice)

    async def close(self) -> None:
        for task in self.requests.values():
            task.cancel()
        await asyncio.gather(*self.requests.values(), return_exceptions=True)

    async def _choice(self, identifier: str, packet: dict[str, Any]) -> tuple[dict[str, str], str]:
        worker = self.worker
        await self.ready.wait()
        operation = "request.answer.question.root"
        result = {"behavior": "cancelled"}
        choice = ""
        history = worker.conversation.history
        provider = worker.provider
        payload = packet["request"].get("payload")
        if (
            history and history.native == provider.thread_id == self._thread
            and packet.get("session_id") in (None, history.native) and isinstance(payload, dict)
        ):
            automatic = worker.compaction_mode().effective == "off" or worker.dismissed_resume_compaction()
            interactive = not automatic and provider.permits(operation)
            if self._opened:
                self._opened(identifier, getattr(packet, "raw", None), interactive)
            if automatic:
                result = {"behavior": "completed", "result": "continue"}
            elif interactive:

                def count(key: str) -> int:
                    value = payload.get(key)
                    return (
                        max(0, int(value))
                        if (type(value) is int or type(value) is float and math.isfinite(value))
                        else 0
                    )

                minutes = count("sessionAgeMinutes")
                age = f"{minutes // 60}h {minutes % 60}m" if minutes >= 60 else f"{minutes}m"
                choices = {
                    "Compact and continue": "compact",
                    "Keep full history": "continue",
                    "Don't ask again": "never",
                }
                try:
                    choice, _ = await worker.session.ask(
                        "question",
                        f"This session is {age} old and uses {count('estimatedTokens'):,} tokens. "
                        "Compact it before continuing?",
                        " · ".join(choices) + " (keeps full history for this conversation)",
                        choices.__contains__,
                        operation=operation,
                        request_id=identifier,
                        choices=tuple(choices),
                    )
                except asyncio.CancelledError:
                    asyncio.get_running_loop().call_soon(worker.session.answer_closed, identifier)
                    raise
                if (
                    worker.provider is provider
                    and worker.conversation.history is history
                    and provider.permits(operation)
                ):
                    result = {"behavior": "completed", "result": choices[choice]}

        return result, choice
