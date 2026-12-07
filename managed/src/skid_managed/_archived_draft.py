"""Read and replace the words of an archived app editor without waking its writer."""

import re
import sqlite3
from collections import Counter
from contextlib import ExitStack, closing
from pathlib import Path
from typing import Any
from uuid import uuid4

from . import _app_lifecycle as life
from ._app_history import _path, open_history
from ._prompt_text import trim_prompt, valid_prompt
from ._worker_review import _digest, check_editor_size, segment_units

# These are the markdown markers carried by the composer alongside its selected records.
_THREAD_LINK = re.compile(r"\[[^\[\]\r\n]{0,512}\]\(skid-context://v1/thread/([a-zA-Z0-9_-]{1,128})\)")


def visit(row: dict[str, Any]) -> list[str]:
    return [row[k] for k in ("environment", "thread", "provider", "account", "native", "profile", "cwd")]


def saved_content(editor: dict[str, Any]) -> dict[str, Any]:
    return {
        "segments": editor["segments"],
        **({"caret": editor["caret"]} if "caret" in editor else {}),
        "threadReferences": editor.get("threadReferences", []),
        "restoredFiles": editor.get("restoredFiles", []),
    }


def _words(draft: dict[str, Any]) -> tuple[str, list[dict]]:
    """Separate authored text from cited segments and the markers of owned thread references."""
    ids = {ref["contextId"] for ref in draft.get("threadReferences", [])}
    words, kept = [], []
    for part in draft["segments"]:
        if "text" not in part:
            kept.append(part)
            continue
        text = part["text"]
        start = 0
        for match in _THREAD_LINK.finditer(text):
            if match[1] in ids:
                words.append(text[start:match.start()])
                kept.append({"text": match[0]})
                start = match.end()
        words.append(text[start:])
    return "".join(words), kept


def archived_draft(results: Path, row: dict, single_visit: bool, request: dict) -> dict:
    if not isinstance(request, dict):
        raise ValueError("invalid archived draft request")
    write = bool(request)
    unavailable = {"state": "conflict" if write else "missing"}
    if write and (request.keys() != {"text", "version"} or not isinstance(request["version"], str)
                  or not isinstance(request["text"], str)):
        raise ValueError("invalid archived draft replacement")
    owner = visit(row)
    with ExitStack() as stack:
        # The parent defines inherited visibility. Take its lock before the child's, as archive does.
        def open_visit(thread: str) -> sqlite3.Connection | None:
            path = _path(results, thread)
            if not path.is_file():
                return None
            expected = (row["environment"], thread)
            db = stack.enter_context(closing(open_history(path, expected if write else None)))
            stack.enter_context(db)
            db.execute("BEGIN IMMEDIATE" if write else "BEGIN")
            return db if db.execute("SELECT environment,thread FROM app").fetchall() == [expected] else None

        parent = {}
        if row.get("side") and row.get("parent"):
            parent_db = open_visit(row["parent"])
            if parent_db is None:
                return unavailable
            parent = life._state(parent_db)
        db = open_visit(row["thread"])
        if db is None:
            return unavailable
        state = life._state(db)
        inherited = life.inherited_archive(row["thread"], state, parent)
        archive = state.get("archiveId") or inherited
        if state.get("deletedAt") or inherited == "deleted" or not archive:
            return unavailable
        parked: dict[str, Any]
        if "editor" in state:
            parked = state["editor"]
            if parked.get("owner") != owner:
                return unavailable
        else:
            # With no writer to park, a single dormant visit may still have its own ledger.
            if not single_visit:
                return unavailable
            ledgers = life.dormant_ledgers(results, row)
            if len(ledgers) > 1:
                return unavailable
            if not ledgers and (row.get("userAt") is not None or
                    db.execute("SELECT EXISTS(SELECT 1 FROM authored)").fetchone()[0]):
                return unavailable
            editor: dict[str, Any] = ledgers[0].editor if ledgers else {"segments": []}
            parked = {"id": archive + ":" + editor.get("id", "empty"), "draft": saved_content(editor),
                      "revision": editor.get("revision", 0)}
        draft = parked["draft"]
        words, context = _words(draft)
        if parked.get("editRevision"):
            # An archive edit always writes the verbatim replacement as the first segment.
            words = draft["segments"][0]["text"]

        def version() -> str:
            return _digest([owner, archive, parked["id"], parked.get("editRevision") or parked.get("revision", 0), draft])

        current = version()
        if write:
            if request["version"] != current:
                return unavailable
            if request["text"] != words:
                words = request["text"]
                if not valid_prompt(words):
                    return {"state": "too_large"}
                # An explicitly supplied occurrence already carries this retained record. Preserve
                # its literal spelling, and append only the original occurrences still outstanding.
                present = Counter(match[1] for match in _THREAD_LINK.finditer(words))
                segments = [{"text": words}]
                for item in context:
                    marker = _THREAD_LINK.fullmatch(item.get("text", ""))
                    if marker and present[marker[1]]:
                        present[marker[1]] -= 1
                    else:
                        segments.append(item)
                try:
                    check_editor_size(segments)
                except ValueError:
                    return {"state": "too_large"}
                draft.update(segments=segments, caret=len(segment_units([segments[0]])))
                parked = dict(parked, owner=owner, editRevision=str(uuid4()), draft=draft)
                state["editor"] = parked
                life._save(db, state)
                current = version()
        return {"state": "archived", "version": current, "text": words,
                "hasContent": bool(trim_prompt(words) or context or draft.get("threadReferences") or draft.get("restoredFiles")),
                "title": state.get("title") or row.get("title", "")}
