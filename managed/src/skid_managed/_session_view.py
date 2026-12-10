"""Shared review and file custody for one managed conversation."""

from __future__ import annotations

from typing import TYPE_CHECKING

from ._review_view import ReviewView

if TYPE_CHECKING:
    from collections.abc import Callable

    from ._question_history import QuestionFiles


class SessionView:
    def __init__(self) -> None:
        self.review_view = ReviewView()
        self.review_epoch = ""
        self.bind_native_view: Callable[[str], None] | None = None
        self.mcp_sign_in_notices: set[tuple[str, str]] = set()
        self.question_files: QuestionFiles
