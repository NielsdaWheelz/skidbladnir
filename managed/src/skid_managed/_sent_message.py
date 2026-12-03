"""Markdown published by the conversation's own completed send_to_user tool."""

from __future__ import annotations

import json
from typing import Any

from . import _reply_figures
from ._review_items import block, visible_text
from ._shell_blocks import commands

NAME = "send_to_user"
LIMIT = 4000
ACK = "Shown to the user. Don't repeat it."


def _within_limit(text: str) -> bool:
    # T3's JavaScript schema and output projector measure UTF-16 code units.
    return 1 <= len(text.encode("utf-16-le", errors="surrogatepass")) // 2 <= LIMIT


def publish(message: str) -> dict[str, str]:
    if not _within_limit(message):
        raise ValueError("message must contain 1 to 4000 UTF-16 code units")
    return {"sentMessage": message, "message": ACK}


def published_block(
    provider: str, thread: str, turn: str, item: str, cutoff: str | None, result: Any
) -> dict[str, Any] | None:
    if isinstance(result, dict):
        if result.get("isError"):
            return None
        result = result.get("structuredContent") or result.get("content")
    if isinstance(result, list) and len(result) == 1 and isinstance(result[0], dict):
        result = result[0].get("text")
    if isinstance(result, str):
        try:
            result = json.loads(result)
        except ValueError:
            return None
    text = result.get("sentMessage") if isinstance(result, dict) else None
    if not isinstance(text, str) or not text.strip() or not _within_limit(text):
        return None
    row = block(provider, thread, turn, item, "assistant_message", cutoff, text)
    if lines := commands(text):
        row["shellLines"] = lines
    if "\r\n" in text:
        # Keep Markdown line endings citable while escaping other terminal controls.
        row["visibleText"] = "\r\n".join(visible_text(line) for line in text.split("\r\n"))
    return _reply_figures.assistant(row, text)
