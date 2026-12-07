"""App-written context is scoped to one captured item and sent as untrusted user input."""

from __future__ import annotations

import hashlib
import json
import logging
import sqlite3
from dataclasses import replace
from datetime import UTC, datetime
from typing import TYPE_CHECKING, Any, overload

from ._input_attachments import ComposedInput, Input
from ._prompt_text import trim_prompt
from .errors import UnsupportedCapability

if TYPE_CHECKING:
    from ._app_history import AppHistory


def update(history: AppHistory, app_id: str, params: dict) -> dict:
    if set(params) - {"content", "structuredContent"}:
        raise ValueError("unexpected app context field")
    content = params.get("content", [])
    if not isinstance(content, list) or not all(
        isinstance(part, dict) and part.get("type") == "text" and isinstance(part.get("text"), str)
        for part in content
    ):
        raise ValueError("app context accepts text blocks")
    texts = [part["text"] for part in content]
    if "structuredContent" in params:
        structured = params["structuredContent"]
        if not isinstance(structured, dict):
            raise ValueError("structured app context must be an object")
        texts.append(
            json.dumps(structured, ensure_ascii=False, separators=(",", ":"), allow_nan=False)
        )
    text = "\n".join(texts)
    if len(text.encode()) > 16 * 1024:
        raise ValueError("app context exceeds 16 KiB")
    value = text if trim_prompt(text) else None
    now = datetime.now(UTC).isoformat(timespec="microseconds")
    with history.db:
        row = history.db.execute(
            """UPDATE mcp_apps SET context_text=?, context_updated=?,
                context_seen=CASE WHEN ? IS NULL THEN NULL ELSE context_seen END
                WHERE id=? AND session=?""",
            (value, now if value else None, value, app_id, history.session),
        )
        if row.rowcount != 1:
            raise PermissionError("the selected app is not in this native visit")
    return {}


def freeze(history: AppHistory, entry: dict, *, separate: bool, all_notes: bool = False) -> None:
    """Keep the exact offered revision for retries, including a lost native acknowledgement."""
    if "mcp_context" in entry:
        return
    try:
        rows = history.db.execute(
            """SELECT id, context_text, context_updated, context_seen FROM mcp_apps
                WHERE session=? AND context_text IS NOT NULL ORDER BY context_updated, id""",
            (history.session,),
        ).fetchall()
    except sqlite3.Error as exc:
        logging.getLogger(__name__).warning("could not read app context for the current native visit")
        raise UnsupportedCapability("App context is unavailable for this native visit") from exc
    notes = []
    for app, text, updated, seen in rows:
        digest = hashlib.sha256(text.encode()).hexdigest()
        if all_notes or digest != seen:
            notes.append([app, updated, digest, text])
    if notes:
        entry["mcp_context"] = {"session": history.session, "separate": separate, "notes": notes}


@overload
def project(prompt: ComposedInput, offer: dict | None) -> ComposedInput: ...


@overload
def project(prompt: str, offer: dict | None) -> Input: ...


def project(prompt: Input, offer: dict | None) -> Input:
    if not offer:
        return prompt
    prompt = offer["base_text"] if isinstance(prompt, str) else replace(prompt, text=offer["base_text"])
    if offer["separate"]:
        # The enrolled Codex turn/start and turn/steer accept untrusted additionalContext.
        if isinstance(prompt, str):
            prompt = ComposedInput(prompt, ())
        return replace(
            prompt,
            additional_context={
                f"mcp_app_{app}": {"kind": "untrusted", "value": text}
                for app, _, _, text in offer["notes"]
            },
        )
    # Claude messages and native queued submissions carry their context as user input.
    # Keep one native text item so the authored prompt overlay can replace it exactly.
    notes = "\n".join(
        f'<external_mcp_app_{app} updated_at="{updated}">{text}</external_mcp_app_{app}>'
        for app, updated, _, text in offer["notes"]
    )
    body = prompt if isinstance(prompt, str) else prompt.text
    text = f"{notes}\n\n{body}"
    return text if isinstance(prompt, str) else replace(prompt, text=text)


def acknowledge(history: AppHistory, offer: dict[str, Any]) -> None:
    if history.session == offer["session"]:
        history.db.executemany(
            """UPDATE mcp_apps SET context_seen=? WHERE id=? AND session=? AND context_updated=?""",
            [
                (digest, app, history.session, updated)
                for app, updated, digest, _ in offer["notes"]
            ],
        )
