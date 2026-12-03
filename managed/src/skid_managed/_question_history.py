"""Own a submitted answer's host paths until its last retained native turn is gone."""

from __future__ import annotations

import fcntl
import json
import os
import shutil
import sqlite3
from collections.abc import Callable, Iterator, Mapping
from contextlib import closing, contextmanager
from pathlib import Path
from typing import NamedTuple
from uuid import UUID, uuid4, uuid5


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
            yield db

    def submitted(
        self, native: str, turn: str, origin: str, action: str, question: str, names: list[str]
    ) -> None:
        # Only these two, canonical app UUIDs can ever form a filesystem address.
        if str(UUID(origin)) != origin or str(UUID(action)) != action or not turn or not question:
            raise ValueError("incomplete submitted question owner")
        directory = self.root / origin / action
        paths = [directory / str(index) / name for index, name in enumerate(names)]
        body = "files attached to this answer\n" + "\n".join(
            json.dumps(str(path), ensure_ascii=False) for path in paths
        )
        with self._write() as db:
            db.execute("INSERT OR IGNORE INTO answers VALUES (?,?,?)", (origin, action, body))
            db.execute(
                "INSERT OR IGNORE INTO owners VALUES (?,?,?,?,?,?)",
                (self.account, native, turn, origin, action, question),
            )
            for pin, lease, generation in db.execute(
                "SELECT id,lease,generation FROM forks WHERE account=? AND source=?",
                (self.account, native),
            ).fetchall():
                if self._generation_finished(lease, generation):
                    db.execute("DELETE FROM forks WHERE id=?", (pin,))
                    continue
                db.execute(
                    "INSERT OR IGNORE INTO owners VALUES (?,?,?,?,?,?)",
                    (self.account, pin, turn, origin, action, question),
                )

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

    @contextmanager
    def fork(self, source: str) -> Iterator[str]:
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
        try:
            yield pin
        except BaseException:
            self.uncertain_fork(pin)
            raise

    def copying_files(self, pin: str) -> bool:
        with closing(sqlite3.connect(self.path)) as db:
            return (
                db.execute(
                    "SELECT 1 FROM owners WHERE account=? AND native=? LIMIT 1", (self.account, pin)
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
            db.execute("DELETE FROM forks WHERE id=? AND account=?", (pin, self.account))
            self._drop(db, pin, lambda _: True)

    def uncertain_fork(self, pin: str) -> None:
        # Keep precisely what this unobserved copy might hold; future submissions
        # can never enter a closed attempt.
        with self._write() as db:
            db.execute("DELETE FROM forks WHERE id=? AND account=?", (pin, self.account))

    def cut(self, native: str, removed: Callable[[str], bool]) -> None:
        if self.path.exists():
            with self._write() as db:
                self._drop(db, native, removed)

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
            if not db.execute(
                "SELECT 1 FROM owners WHERE origin=? AND action=? LIMIT 1", (origin, action)
            ).fetchone():
                db.execute("DELETE FROM answers WHERE origin=? AND action=?", (origin, action))
                path = self.root / origin / action
                if path.exists():
                    shutil.rmtree(path)
