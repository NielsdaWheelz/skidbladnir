"""The live tmux pane for a managed worker."""

from __future__ import annotations

from bisect import bisect_right
from collections.abc import Callable, Coroutine
from contextlib import nullcontext
from typing import Any

from prompt_toolkit import PromptSession
from prompt_toolkit.application import set_app
from prompt_toolkit.buffer import Buffer
from prompt_toolkit.document import Document
from prompt_toolkit.filters import Condition
from prompt_toolkit.key_binding import KeyBindings, KeyPressEvent
from prompt_toolkit.keys import Keys
from prompt_toolkit.patch_stdout import patch_stdout
from prompt_toolkit.search import stop_search
from wcwidth import iter_graphemes, wcwidth

from ._prompt_text import trim_prompt, valid_prompt
from ._review_items import display_json, visible_text
from ._session_interaction import ANSWER_UNAVAILABLE, SessionInteraction
from ._worker_review import ReviewInputs, segment_units
from ._worker_terminal_focus import ReportFocus, TerminalFocus

_DRAFT_CONTROLS = {i: "�" for i in (*range(32), *range(127, 160)) if i not in (9, 10)}


def _display_draft(text: str) -> str:
    # prompt_toolkit merges each zero-width code point into its preceding cell.
    # Bound that cell's displayed text while keeping every editor offset intact.
    cells = []
    combining = 0
    for char in text.translate(_DRAFT_CONTROLS):
        if wcwidth(char) == 0:
            combining += 1
            if combining > 32:
                char = "�"
                combining = 0
        else:
            combining = 0
        cells.append(char)
    return "".join(cells)


class WorkerTerminal:
    def __init__(
        self,
        session: SessionInteraction,
        submit: Callable[[str], None],
        control: Callable[[str], Coroutine[Any, Any, None]],
        reply: Callable[[str, str, str], Coroutine[Any, Any, None]],
    ) -> None:
        self.session = session
        self._selected = ""
        self._editor: ReviewInputs | None = None
        self._caret = 0
        self._draft_positions = [0]
        self._parked_draft: Document | None = None
        self._later = ""
        typing = Condition(lambda: not self.session.prompts)
        keys = KeyBindings()

        @keys.add("c-r", filter=~typing, eager=True)
        @keys.add("c-s", filter=~typing, eager=True)
        def _keep_answer_focused(event: KeyPressEvent) -> None:
            pass

        @keys.add("c-c", eager=True)
        def _interrupt(event: KeyPressEvent) -> None:
            if self.session.prompts:
                event.current_buffer.reset()
            event.app.create_background_task(control("interrupt"))

        @keys.add("enter", eager=True)
        def _submit(event: KeyPressEvent) -> None:
            if not self.session.prompts:
                submit("direct")
                return
            buffer = event.current_buffer
            text = buffer.text
            prompt = self.session.prompts[0]
            answer = self._selected or text
            if not prompt.enabled():
                self.show(ANSWER_UNAVAILABLE)
                return
            if not answer or not prompt.accepts(answer):
                self.show(prompt.instructions)
                return
            buffer.reset()
            event.app.create_background_task(
                reply(prompt.id, answer, text if self._selected else "")
            )

        @keys.add(
            "tab",
            filter=Condition(lambda: bool(self.session.prompts) and self.session.prompts[0].allows_note),
            eager=True,
        )
        def _choice_note(event: KeyPressEvent) -> None:
            prompt = self.session.prompts[0]
            buffer = event.current_buffer
            if not self._selected and buffer.text in prompt.choices:
                self._selected = buffer.text
                buffer.reset()
                event.app.invalidate()

        @keys.add(
            "c-g",
            filter=Condition(lambda: bool(self.session.prompts) and self.session.prompts[0].allows_skip),
            eager=True,
        )
        def _skip(event: KeyPressEvent) -> None:
            if self.session.prompts[0].enabled():
                event.app.create_background_task(reply(self.session.prompts[0].id, "", ""))

        @keys.add("escape", "up", filter=typing, eager=True)
        @keys.add("s-left", filter=typing, eager=True)
        def _recall(event: KeyPressEvent) -> None:
            event.app.create_background_task(control("queue.recall"))

        @keys.add("tab", filter=typing, eager=True)
        def _queue(event: KeyPressEvent) -> None:
            submit("queue")

        # The display buffer is read-only. Its default search keys are draft text here.
        @keys.add("n", filter=typing)
        @keys.add("N", filter=typing)
        @keys.add("/", filter=typing)
        @keys.add("?", filter=typing)
        @keys.add(Keys.Any, filter=typing)
        @keys.add(Keys.BracketedPaste, filter=typing, eager=True)
        def _type(event: KeyPressEvent) -> None:
            self._insert(event.data.replace("\r\n", "\n").replace("\r", "\n"))

        @keys.add("escape", "enter", filter=typing, eager=True)
        def _newline(event: KeyPressEvent) -> None:
            self._insert("\n")

        @keys.add("backspace", filter=typing, eager=True)
        def _backspace(event: KeyPressEvent) -> None:
            if self._editor is not None and self._editor.claimed():
                self._later = "".join(list(iter_graphemes(self._later))[:-1])
                self._editor.data["ttyLater"] = self._later
                self._editor.save()
                self.changed()
            elif self._caret > 0:
                self._edit(self._caret - 1, self._caret, "", self._caret - 1)

        @keys.add("delete", filter=typing, eager=True)
        def _delete(event: KeyPressEvent) -> None:
            if self._caret < len(self._units()):
                self._edit(self._caret, self._caret + 1, "", self._caret)

        @keys.add("left", filter=typing, eager=True)
        @keys.add("c-b", filter=typing, eager=True)
        def _left(event: KeyPressEvent) -> None:
            self._caret = max(0, self._caret - 1)
            self.changed()

        @keys.add("right", filter=typing, eager=True)
        @keys.add("c-f", filter=typing, eager=True)
        def _right(event: KeyPressEvent) -> None:
            self._caret = min(len(self._units()), self._caret + 1)
            self.changed()

        @keys.add("home", filter=typing, eager=True)
        @keys.add("c-a", filter=typing, eager=True)
        def _home(event: KeyPressEvent) -> None:
            self._caret = 0
            self.changed()

        @keys.add("end", filter=typing, eager=True)
        @keys.add("c-e", filter=typing, eager=True)
        def _end(event: KeyPressEvent) -> None:
            self._caret = len(self._units())
            self.changed()

        self._input: PromptSession[str] = PromptSession(
            self._label, key_bindings=keys, multiline=True
        )
        self._input.default_buffer.read_only = typing
        self._input.default_buffer.on_cursor_position_changed += self._move_caret

    def _move_caret(self, buffer: Buffer) -> None:
        if not self.session.prompts and not (self._editor and self._editor.claimed()):
            self._caret = bisect_right(self._draft_positions, buffer.cursor_position) - 1

    def attach(self, editor: ReviewInputs) -> None:
        self._editor = editor
        self._later = editor.data.get("ttyLater", "")
        self._caret = min(editor.editor.get("caret", len(self._units())), len(self._units()))
        self.changed()

    def _units(self) -> list[str | dict[str, Any]]:
        return segment_units(self._editor.editor["segments"]) if self._editor else []

    def _insert(self, text: str) -> None:
        if self._editor is None:
            return
        if self._editor.claimed():
            if (trimmed := trim_prompt(self._later + text)) and not valid_prompt(trimmed):
                self.show("local text exceeds the editor limit")
                return
            self._later += text
            self._editor.data["ttyLater"] = self._later
            self._editor.save()
            self.changed()
            return
        prefix = self._units()[: self._caret]
        # Only the trailing text run can join the first inserted grapheme.
        tail = []
        for unit in reversed(prefix):
            if not isinstance(unit, str):
                break
            tail.append(unit)
        left = "".join(reversed(tail))
        caret = self._caret - len(tail) + sum(1 for _ in iter_graphemes(left + text))
        self._edit(self._caret, self._caret, text, caret)

    def _edit(self, start: int, end: int, text: str, caret: int) -> None:
        if self._editor is None or self._editor.claimed():
            return
        try:
            self._caret = self._editor.replace(start, end, [{"text": text}], caret)
        except ValueError:
            self.show("restoring an earlier prompt" if self._editor.editing_prompt else "draft exceeds the editor limit")
            return
        self._editor.save()
        self.changed()

    def changed(self, *, restored_draft: bool = False) -> None:
        if restored_draft:
            self._caret = len(self._units())
            self._parked_draft = None
        if self.session.prompts:
            return
        if self._later and self._editor and not self._editor.claimed() and not self.session.draft:
            text, self._later = self._later, ""
            self._editor.data.pop("ttyLater", None)
            self._caret = 0
            self._insert(text)
            return
        units = self._units()
        self._caret = min(self._caret, len(units))
        display = []
        positions = [0]
        number = 0
        for unit in units:
            if not isinstance(unit, str):
                number += 1
                unit = f"[{number}]"
            display.append(unit)
            positions.append(positions[-1] + len(unit))
        self._draft_positions = positions
        position = positions[self._caret]
        text = "".join(display)
        if self._later:
            text += f"  · local text: {self._later}"
            if self._editor and self._editor.claimed():
                position = len(text)
        # Keep editor offsets while rendering authored controls as inert cells.
        text = _display_draft(text)
        parked, self._parked_draft = self._parked_draft, None
        # Restore the exact visible position only if it still describes this draft.
        if parked is not None and parked.text == text:
            position = parked.cursor_position
        self._input.default_buffer.set_document(Document(text, position), bypass_readonly=True)
        self._input.app.invalidate()

    def _label(self) -> str:
        if not self.session.prompts:
            return "> "
        if self._selected:
            return "note> "
        return "approve> " if self.session.prompts[0].kind == "approval" else "answer> "

    def show(self, message: str) -> None:
        print(visible_text(message), flush=True)

    def _show_prompt(self) -> None:
        prompt = self.session.prompts[0]
        enabled = prompt.enabled()
        self.show(f"{prompt.message}\n{prompt.instructions if enabled else ANSWER_UNAVAILABLE}")
        if enabled and prompt.form:
            self.show(f"{prompt.form['label']} · enter the answers as a json object")
            fields = prompt.form["fields"]
            defaults = {field["key"]: field["default"] for field in fields if "default" in field}
            if defaults or not fields:
                text = display_json(defaults)
                self._input.default_buffer.document = Document(text, cursor_position=len(text))
            if not fields:
                self.show("there are no fields to fill. enter sends the empty object.")
            for field in fields:
                details = [field["kind"], "required" if field["required"] else "optional"]
                if choices := field.get("choices"):
                    labels = field.get("choiceLabels", {})
                    details.append("one of " + ", ".join(
                        f"{display_json(value)} ({labels[value]})" if value in labels else display_json(value)
                        for value in choices
                    ))
                if "min" in field:
                    details.append(f"minimum {field['min']}")
                if "default" in field:
                    details.append("default " + display_json(field["default"]))
                if description := field.get("description"):
                    details.append(description)
                label = field["label"]
                if label != field["key"]:
                    label += f" ({field['key']})"
                self.show(f"  {label} · " + " · ".join(details))
        if enabled and prompt.allows_note:
            self.show("enter a choice, then tab to add a note")
        if enabled and prompt.allows_skip:
            self.show("ctrl-g to leave this question unanswered")
        self._input.app.invalidate()

    def active_prompt_changed(self, *, was_empty: bool) -> None:
        buffer = self._input.default_buffer
        if was_empty:
            with set_app(self._input.app):
                stop_search()
            self._parked_draft = buffer.document
        self._selected = ""
        buffer.reset()
        if self.session.prompts:
            self._show_prompt()
        else:
            self.changed()

    async def run(self, report_focus: ReportFocus | None = None) -> None:
        window = self.session.review_view.window
        focus = TerminalFocus(window.lifetime, report_focus) if window and report_focus else None
        with patch_stdout():
            async with focus.observe(self._input.app) if focus else nullcontext():
                self.show("worker ready. enter to send · tab to queue · ctrl-c to interrupt")
                self.changed()
                await self._input.prompt_async(default=self._input.default_buffer.document)
