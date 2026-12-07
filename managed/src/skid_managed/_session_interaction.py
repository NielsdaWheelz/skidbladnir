"""Provider requests, answers and editor observations for one live session."""
from __future__ import annotations

import asyncio
from collections.abc import Callable, Sequence
from dataclasses import dataclass
from typing import Any, Literal, Protocol
from uuid import uuid4

from ._question_history import QuestionFiles
from ._review_items import visible_text
from ._review_view import ReviewView
from ._worker_review import ReviewInputs

type Interaction = Literal["approval", "question"]
ANSWER_UNAVAILABLE = "answer not verified for this request on this provider build and profile"


class SessionObserver(Protocol):
    def show(self, message: str) -> None: ...
    def changed(self, *, restored_draft: bool = False) -> None: ...
    def active_prompt_changed(self, *, was_empty: bool) -> None: ...


@dataclass
class PendingPrompt:
    id: str
    kind: Interaction
    enabled: Callable[[], bool]
    message: str
    instructions: str
    accepts: Callable[[str], bool]
    answer: asyncio.Future[tuple[str, str]]
    request_id: str
    work_id: str
    choices: tuple[str, ...]
    allows_text: bool
    file_source: tuple[str, str] | None
    note_available: bool | Callable[[], bool]
    allows_skip: bool
    form: dict[str, Any] | None

    @property
    def allows_note(self) -> bool:
        return self.note_available() if callable(self.note_available) else self.note_available


class SessionInteraction:
    def __init__(self) -> None:
        self.observer: SessionObserver | None = None
        self.review_epoch = ""
        self.review_view = ReviewView()
        self.bind_native_view: Callable[[str], None] | None = None
        self.mcp_sign_in_notices: set[tuple[str, str]] = set()
        self.question_files: QuestionFiles
        self.answers_enabled: Callable[[str], bool] = lambda _: False
        self._prompts: list[PendingPrompt] = []
        self.requests_changed: Callable[[], None] = lambda: None
        self._editor: ReviewInputs | None = None

    @property
    def prompts(self) -> Sequence[PendingPrompt]:
        return self._prompts

    def show(self, message: str) -> None:
        if self.observer:
            self.observer.show(message)

    def changed(self, *, restored_draft: bool = False) -> None:
        if self.observer:
            self.observer.changed(restored_draft=restored_draft)

    def bind_editor(self, editor: ReviewInputs) -> None:
        self._editor = editor

    @property
    def revision(self) -> int:
        return self._editor.editor["revision"] if self._editor else 0

    @property
    def draft(self) -> bool:
        return bool(self._editor and self._editor.editor["segments"])

    @property
    def interaction(self) -> Interaction | None:
        return self._prompts[0].kind if self._prompts else None

    @property
    def pending_interactions(self) -> list[dict[str, Any]]:
        return [
            {
                "id": prompt.id,
                "kind": prompt.kind,
                "message": visible_text(prompt.message),
                "instructions": visible_text(prompt.instructions),
                **({"request_id": prompt.request_id} if prompt.request_id else {}),
                **({"work_id": prompt.work_id} if prompt.work_id else {}),
                **({"choices": list(prompt.choices)} if prompt.choices else {}),
                **({"form": prompt.form} if prompt.form is not None else {}),
                "allows_text": prompt.allows_text,
                **({"allows_attachments": True} if prompt.file_source else {}),
                **({"allows_note": True} if prompt.allows_note else {}),
                **({"allows_skip": True} if prompt.allows_skip else {}),
                **({} if prompt.enabled() else {"answer_unavailable_reason": ANSWER_UNAVAILABLE}),
            }
            for prompt in self._prompts
            if not prompt.answer.done()
        ]

    def question_file_source(self, interaction: str) -> tuple[str, str] | None:
        return next((p.file_source for p in self._prompts if p.id == interaction), None)

    def answer(self, interaction: str, text: str, note: str = "") -> str:
        for prompt in self._prompts:
            if prompt.id == interaction and not prompt.answer.done():
                if not prompt.enabled():
                    return "unavailable"
                if note and text not in prompt.choices:
                    return "invalid"
                if note and not prompt.allows_note:
                    return "unavailable" if callable(prompt.note_available) else "invalid"
                if not (
                    (text and prompt.accepts(text))
                    or (not text and prompt.allows_skip and not note)
                ):
                    return "invalid"
                prompt.answer.set_result((text, note))
                return "recorded"
        return "changed"

    def answer_submitted(self, request_id: str) -> None:
        if self._editor is not None:
            history = self.review_view.history
            self._editor.answer_disposition(
                request_id, "submitted", history.sync_question_files if history else None
            )

    def answer_closed(self, request_id: str) -> None:
        if self._editor is not None:
            self._editor.answer_disposition(request_id, "closed")

    async def ask(
        self,
        kind: Interaction,
        message: str,
        instructions: str,
        accepts: Callable[[str], bool],
        *,
        operation: str,
        source_available: Callable[[], bool] | None = None,
        request_id: str = "",
        work_id: str = "",
        choices: Sequence[str] = (),
        allows_text: bool = False,
        file_source: tuple[str, str] | None = None,
        allows_note: bool | Callable[[], bool] = False,
        allows_skip: bool = False,
        form: dict[str, Any] | None = None,
    ) -> tuple[str, str]:
        prompt = PendingPrompt(
            str(uuid4()),
            kind,
            lambda: (
                self.answers_enabled(operation) and (source_available is None or source_available())
            ),
            message,
            instructions,
            accepts,
            asyncio.get_running_loop().create_future(),
            request_id,
            work_id,
            tuple(choices),
            allows_text or (kind == "question" and not choices),
            file_source,
            allows_note,
            allows_skip,
            form,
        )
        first = not self._prompts
        self._prompts.append(prompt)
        try:
            self.requests_changed()
            if first and self.observer:
                self.observer.active_prompt_changed(was_empty=True)
            return await prompt.answer
        finally:
            active = self._prompts[0] is prompt
            self._prompts.remove(prompt)
            self.requests_changed()
            if active and self.observer:
                self.observer.active_prompt_changed(was_empty=False)
