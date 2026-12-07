"""Own attached host paths until their last retained native turn is gone."""

from __future__ import annotations

import fcntl
import json
import os
import shutil
import sqlite3
from collections.abc import Callable, Iterable, Iterator, Mapping
from contextlib import closing, contextmanager
from pathlib import Path
from typing import NamedTuple
from uuid import UUID, uuid4, uuid5

from ._question_files import named_file


class SubmittedFiles(NamedTuple):
    turn: str
    request: str
    body: str
    action: str


class QuestionFiles:
    def __init__(self, results: Path, account: str, socket_name: str = "") -> None:
        self.path = results / "question-files.sqlite3"
        self.root = results.parent / "review-passages" / "question-files"
        self.account = account
        self.lease = f"managed-{socket_name}.lock" if socket_name else ""

    @contextmanager
    def _write(self) -> Iterator[sqlite3.Connection]:
        self.path.touch(mode=0o600, exist_ok=True)
        with closing(sqlite3.connect(self.path)) as db, db:
            db.execute("BEGIN IMMEDIATE")
            db.execute("""CREATE TABLE IF NOT EXISTS owners(
                account TEXT, native TEXT, turn TEXT, origin TEXT, action TEXT, question TEXT,
                PRIMARY KEY(account,native,turn,origin,action))""")
            db.execute("""CREATE TABLE IF NOT EXISTS answers(
                origin TEXT, action TEXT, body TEXT NOT NULL, PRIMARY KEY(origin,action))""")
            db.execute("""CREATE TABLE IF NOT EXISTS forks(
                id TEXT PRIMARY KEY, account TEXT, source TEXT, lease TEXT, generation TEXT)""")
            # The native turn is unknown at dispatch. Each verified fork records only
            # the original-to-current turn pairs that file could have travelled with.
            db.execute("""CREATE TABLE IF NOT EXISTS pending_files(
                account TEXT, native TEXT, origin TEXT, action TEXT, original_turn TEXT, turn TEXT,
                PRIMARY KEY(account,native,origin,action,original_turn,turn))""")
            yield db

    def prepare(self, native: str, origin: str, action: str) -> None:
        if not native or str(UUID(origin)) != origin or str(UUID(action)) != action:
            raise ValueError("incomplete pending prompt file owner")
        with self._write() as db:
            scopes = (native, *self._active_forks(db, native))
            db.executemany(
                "INSERT OR IGNORE INTO pending_files VALUES (?,?,?,?,'','')",
                [(self.account, owner, origin, action) for owner in scopes],
            )

    def abandon(self, origin: str, action: str) -> None:
        """A definite refusal or withdrawal proves that no native turn received this input."""
        if str(UUID(origin)) != origin or str(UUID(action)) != action:
            raise ValueError("invalid prompt file owner")
        with self._write() as db:
            deleted = db.execute(
                "DELETE FROM pending_files WHERE account=? AND origin=? AND action=?",
                (self.account, origin, action),
            )
            if deleted.rowcount:
                self._prune(db, origin, action)

    def submitted(
        self, native: str, turn: str, origin: str, action: str, question: str, names: Iterable[tuple[int, str]]
    ) -> None:
        # Only these two, canonical app UUIDs can ever form a filesystem address.
        if str(UUID(origin)) != origin or str(UUID(action)) != action or not turn or not native:
            raise ValueError("incomplete submitted file owner")
        directory = self.root / origin / action
        paths = [directory / named_file(index, name) for index, name in names]
        label = "files attached to this answer" if question else "files attached to this prompt"
        body = label + "\n" + "\n".join(
            json.dumps(str(path), ensure_ascii=False) for path in paths
        )
        with self._write() as db:
            db.execute("INSERT OR IGNORE INTO answers VALUES (?,?,?)", (origin, action, body))
            db.execute(
                "INSERT OR IGNORE INTO owners VALUES (?,?,?,?,?,?)",
                (self.account, native, turn, origin, action, question),
            )
            if not question:
                db.execute(
                    """INSERT OR IGNORE INTO owners
                    SELECT account,native,CASE WHEN turn='' THEN ? ELSE turn END,origin,action,''
                    FROM pending_files WHERE account=? AND origin=? AND action=?
                    AND original_turn IN ('',?)""",
                    (turn, self.account, origin, action, turn),
                )
                db.execute(
                    "DELETE FROM pending_files WHERE account=? AND origin=? AND action=?",
                    (self.account, origin, action),
                )
            for pin in self._active_forks(db, native):
                db.execute(
                    "INSERT OR IGNORE INTO owners VALUES (?,?,?,?,?,?)",
                    (self.account, pin, turn, origin, action, question),
                )

    def _active_forks(self, db: sqlite3.Connection, source: str) -> Iterator[str]:
        for pin, lease, generation in db.execute(
            "SELECT id,lease,generation FROM forks WHERE account=? AND source=?",
            (self.account, source),
        ).fetchall():
            if self._generation_finished(lease, generation):
                db.execute("DELETE FROM forks WHERE id=?", (pin,))
            else:
                yield pin

    def _generation_finished(self, lease: str, generation: str) -> bool:
        # A native daemon can keep running after the worker dies. The managed
        # generation lock covers both. Keep earlier uncertain copies in custody.
        if not lease or not generation:
            return False
        try:
            with (self.path.parent / lease).open("rb") as witness:
                try:
                    fcntl.flock(witness, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except BlockingIOError:
                    current = witness.readline(64).strip()
                    return bool(current and current != generation.encode())
                return True
        except OSError:
            return False

    def history(self, native: str) -> dict[str, SubmittedFiles]:
        if not self.path.exists():
            return {}
        with closing(sqlite3.connect(self.path.as_uri() + "?mode=ro", uri=True)) as db:
            db.execute("BEGIN")
            if not db.execute("SELECT 1 FROM sqlite_schema WHERE name='owners'").fetchone():
                return {}
            return {
                str(uuid5(UUID(origin), "question-files:" + action)): SubmittedFiles(
                    turn, question, body, action
                )
                for origin, action, turn, question, body in db.execute(
                    """SELECT origin,action,turn,question,body FROM owners JOIN answers USING(origin,action)
                   WHERE account=? AND native=? ORDER BY owners.rowid""",
                    (self.account, native),
                )
            }

    def begin_fork(self, source: str) -> str:
        # A competing cut may settle while native is materializing the child. Its
        # paths stay in custody even if the native reply or this process is lost.
        pin = "fork/" + str(uuid4())
        with self._write() as db:
            db.execute(
                "INSERT INTO forks VALUES (?,?,?,?,?)",
                (pin, self.account, source, self.lease, os.environ.get("SKID_LAUNCH_ID", "")),
            )
            db.execute(
                """INSERT INTO owners SELECT account,?,turn,origin,action,question
                FROM owners WHERE account=? AND native=?""",
                (pin, self.account, source),
            )
            db.execute(
                """INSERT INTO pending_files SELECT account,?,origin,action,original_turn,turn
                FROM pending_files WHERE account=? AND native=?""",
                (pin, self.account, source),
            )
        # A timed-out request may still fork after its caller stops waiting. Keep
        # observing submitted answers until the native outcome or generation is known.
        return pin

    def copying_files(self, pin: str) -> bool:
        with closing(sqlite3.connect(self.path)) as db:
            return (
                db.execute(
                    """SELECT 1 FROM owners WHERE account=?1 AND native=?2
                    UNION ALL SELECT 1 FROM pending_files WHERE account=?1 AND native=?2 LIMIT 1""",
                    (self.account, pin),
                ).fetchone()
                is not None
            )

    def finish_fork(self, pin: str, child: str, turns: Mapping[str, str]) -> None:
        """Use the actual saved child's turn identities, including Claude's rewritten IDs."""
        with self._write() as db:
            for original, copied in turns.items():
                db.execute(
                    """INSERT OR IGNORE INTO owners
                    SELECT account,?,?,origin,action,question FROM owners
                    WHERE account=? AND native=? AND turn=?""",
                    (child, copied, self.account, pin, original),
                )
                db.execute(
                    """INSERT OR IGNORE INTO pending_files
                    SELECT account,?,origin,action,CASE WHEN original_turn='' THEN ? ELSE original_turn END,?
                    FROM pending_files WHERE account=? AND native=? AND turn IN ('',?)""",
                    (child, original, copied, self.account, pin, original),
                )
            pending = db.execute(
                "DELETE FROM pending_files WHERE account=? AND native=? RETURNING origin,action",
                (self.account, pin),
            ).fetchall()
            db.execute("DELETE FROM forks WHERE id=? AND account=?", (pin, self.account))
            self._drop(db, pin, lambda _: True)
            for origin, action in set(pending):
                self._prune(db, origin, action)

    def cut(self, native: str, removed: Callable[[str], bool] | None) -> None:
        """A confirmed thread deletion also releases inputs whose turn is still unknown."""
        if self.path.exists():
            with self._write() as db:
                pending = db.execute(
                    "SELECT turn,origin,action FROM pending_files WHERE account=? AND native=?",
                    (self.account, native),
                ).fetchall()
                released = [(turn, origin, action) for turn, origin, action in pending
                            if removed is None or turn and removed(turn)]
                db.executemany(
                    "DELETE FROM pending_files WHERE account=? AND native=? AND turn=? AND origin=? AND action=?",
                    [(self.account, native, *row) for row in released],
                )
                self._drop(db, native, removed or (lambda _: True))
                for origin, action in {(origin, action) for _, origin, action in released}:
                    self._prune(db, origin, action)

    def _drop(self, db: sqlite3.Connection, native: str, removed: Callable[[str], bool]) -> None:
        rows = db.execute(
            "SELECT turn,origin,action FROM owners WHERE account=? AND native=?",
            (self.account, native),
        ).fetchall()
        for turn, origin, action in rows:
            if not removed(turn):
                continue
            db.execute(
                "DELETE FROM owners WHERE account=? AND native=? AND turn=? AND origin=? AND action=?",
                (self.account, native, turn, origin, action),
            )
            self._prune(db, origin, action)

    def _prune(self, db: sqlite3.Connection, origin: str, action: str) -> None:
        if db.execute(
            """SELECT 1 FROM owners WHERE origin=?1 AND action=?2
            UNION ALL SELECT 1 FROM pending_files WHERE origin=?1 AND action=?2 LIMIT 1""",
            (origin, action),
        ).fetchone():
            return
        db.execute("DELETE FROM answers WHERE origin=? AND action=?", (origin, action))
        path = self.root / origin / action
        if path.exists():
            shutil.rmtree(path)
