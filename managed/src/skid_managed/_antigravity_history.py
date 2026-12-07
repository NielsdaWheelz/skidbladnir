"""Corroborate one ACP prompt reply against its native session's SQLite steps."""

from __future__ import annotations

import re
import sqlite3
import stat
import time
from collections.abc import Iterator
from contextlib import closing, contextmanager
from dataclasses import dataclass
from pathlib import Path
from typing import Literal


@dataclass(frozen=True)
class PromptCursor:
    path: Path
    directory_id: tuple[int, int]
    file_id: tuple[int, int] | None
    last_index: int


def _identity(path: Path, kind: int) -> tuple[int, int]:
    entry = path.lstat()
    if stat.S_IFMT(entry.st_mode) != kind or path.resolve(strict=True) != path:
        raise ValueError("unexpected native history path")
    return entry.st_dev, entry.st_ino


@contextmanager
def _read(path: Path) -> Iterator[sqlite3.Connection]:
    with closing(sqlite3.connect(path.as_uri() + "?mode=ro", uri=True, timeout=0.1)) as database:
        deadline = time.monotonic() + 0.1
        database.set_progress_handler(lambda: time.monotonic() >= deadline, 1000)
        yield database


def begin_prompt(profile_directory: Path, session_id: str) -> PromptCursor | None:
    """Capture the native watermark before the session owner submits its sole in-flight prompt."""
    if not profile_directory.is_absolute() or not re.fullmatch(r"[a-zA-Z0-9_-]+", session_id):
        return None
    try:
        directory = profile_directory.resolve(strict=True) / "antigravity-cli" / "conversations"
        directory_id = _identity(directory, stat.S_IFDIR)
        path = directory / f"{session_id}.db"
        try:
            file_id = _identity(path, stat.S_IFREG)
        except FileNotFoundError:
            return PromptCursor(path, directory_id, None, -1)
        with _read(path) as database:
            exists = database.execute(
                "SELECT 1 FROM sqlite_schema WHERE type='table' AND name='steps'"
            ).fetchone()
            index = database.execute("SELECT max(idx) FROM steps").fetchone()[0] if exists else None
        if index is None:
            index = -1
        if not isinstance(index, int) or _identity(path, stat.S_IFREG) != file_id:
            return None
        return PromptCursor(path, directory_id, file_id, index)
    except (OSError, ValueError, RuntimeError, sqlite3.Error):
        return None


def prompt_outcome(cursor: PromptCursor | None, stop_reason: str) -> Literal["answered", "failed", "unknown"]:
    """Classify the correlated wire reply. Text alone cannot establish completion."""
    if stop_reason == "refusal":
        return "failed"
    if cursor is None:
        return "unknown"
    try:
        if _identity(cursor.path.parent, stat.S_IFDIR) != cursor.directory_id:
            return "unknown"
        file_id = _identity(cursor.path, stat.S_IFREG)
        if cursor.file_id is not None and cursor.file_id != file_id:
            return "unknown"
        with _read(cursor.path) as database:
            # Native planner response = 15. The final error step = 17, even on ACP end_turn.
            step = database.execute(
                """SELECT step_type, EXISTS(SELECT 1 FROM steps WHERE idx > ? AND step_type = 15)
                   FROM steps WHERE idx > ? ORDER BY idx DESC LIMIT 1""",
                (cursor.last_index, cursor.last_index),
            ).fetchone()
        if step is not None and _identity(cursor.path, stat.S_IFREG) == file_id:
            if step[0] == 17:
                return "failed"
            if stop_reason == "end_turn" and step[1]:
                return "answered"
    except (OSError, ValueError, RuntimeError, sqlite3.Error):
        pass
    return "unknown"
