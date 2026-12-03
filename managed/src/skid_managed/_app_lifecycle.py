"""Visibility and explicit settlement of a saved app conversation."""

from __future__ import annotations

import json
import sqlite3
from contextlib import closing
from datetime import UTC, datetime
from pathlib import Path
from typing import TYPE_CHECKING, Any

from ._app_history import _path

if TYPE_CHECKING:
    from .worker import Worker


SCHEMA = """
CREATE TABLE IF NOT EXISTS lifecycle(slot INTEGER PRIMARY KEY CHECK(slot=1), body TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS lifecycle_receipts(id TEXT PRIMARY KEY, request TEXT NOT NULL, result TEXT NOT NULL);
"""


def _now() -> str:
    return datetime.now(UTC).isoformat(timespec="microseconds")


def _state(db: sqlite3.Connection) -> dict[str, Any]:
    record = db.execute("SELECT body FROM lifecycle WHERE slot=1").fetchone()
    return json.loads(record[0]) if record else {}


def _save(db: sqlite3.Connection, state: dict[str, Any]) -> None:
    db.execute("INSERT OR REPLACE INTO lifecycle VALUES (1,?)", (json.dumps(state),))


def _public(state: dict[str, Any], now: str) -> dict[str, str]:
    value = {
        key: state[key]
        for key in ("settledAt", "unsettledAt", "snoozedAt", "snoozedUntil", "lastSnoozeWakeAt")
        if key in state
    }
    until = state.get("snoozedUntil", "")
    awake = max(state.get("requestAt", ""), state.get("failedAt", ""))
    if awake <= state.get("snoozedAt", ""):
        awake = ""
    if until and (awake or until <= now):
        value["wokeAt"] = awake or until
    value["state"] = (
        "settled"
        if state.get("settledAt")
        else "snoozed"
        if until > now and not awake
        else "active"
    )
    return value


def status(db: sqlite3.Connection) -> dict[str, str]:
    return _public(_state(db), _now())


def read(
    results: Path, row: dict[str, Any], ident: str = "", match: dict[str, Any] | None = None,
) -> dict[str, Any]:
    path = _path(results, row["thread"])
    with closing(sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)) as db:
        if db.execute("SELECT environment,thread FROM app").fetchall() != [
            (row["environment"], row["thread"])
        ]:
            raise ValueError("app lifecycle changed scope")
        if not db.execute(
            "SELECT 1 FROM sqlite_master WHERE type='table' AND name='lifecycle'"
        ).fetchone():
            return {"state": "missing" if ident else "active"}
        if ident:
            r = db.execute("SELECT request,result FROM lifecycle_receipts WHERE id=?", (ident,)).fetchone()
            if r is None:
                return {"state": "missing"}
            if match is not None and json.loads(r[0]) != match:
                return {"state": "conflict"}
            return json.loads(r[1])
        return status(db)


def prompts(db: sqlite3.Connection, pending: list[dict[str, Any]], root: str | None) -> None:
    """An existing root question can be snoozed. Any outstanding child request needs attention."""
    with db:
        state = _state(db)
        if "snoozedUntil" not in state:
            return
        acknowledged = state.get("questions", [])
        raised = sorted(
            row["id"]
            for row in pending
            if row["kind"] != "question"
            or row.get("work_id")
            and row["work_id"] != root
            or row["id"] not in acknowledged
        )
        if raised == state.get("raised", []):
            return
        state["raised"] = raised
        if raised:
            state["requestAt"] = _now()
        else:
            state.pop("requestAt", None)
        _save(db, state)


def completed(db: sqlite3.Connection, root: str, failed: bool) -> None:
    with db:
        state = _state(db)
        if not state.get("snoozedUntil") or (
            state.get("lastRun") == root and bool(state.get("failedAt")) == failed
        ):
            return
        state["lastRun"] = root
        if failed:
            state["failedAt"] = _now()
        else:
            state.pop("failedAt", None)
        _save(db, state)


def sent(db: sqlite3.Connection, *, scheduled: bool) -> None:
    with db:
        state = _state(db)
        before = dict(state)
        if state.pop("settledAt", None):
            state["unsettledAt"] = _now()
        if not scheduled:
            for key in ("snoozedAt", "snoozedUntil", "questions", "raised", "requestAt"):
                state.pop(key, None)
        if state != before:
            _save(db, state)


def restore(db: sqlite3.Connection, worker: Worker) -> None:
    """Copy a parked editor once per settled visit. Preserve its unsent content."""
    with db:
        state = _state(db)
        parked = state.get("editor")
        if parked is None:
            return
        if worker.inputs.data.get("restored_settlement") != parked["id"]:
            worker.editor.editor.update(
                parked["draft"], revision=worker.editor.editor["revision"] + 1
            )
            worker.inputs.data["restored_settlement"] = parked["id"]
            worker.inputs.save()
        del state["editor"]
        _save(db, state)


def _blocker(worker: Worker, operation: str) -> str:
    if worker.retiring or worker.closed.is_set() or not worker.provider.connected:
        return "the conversation is closing or disconnected"
    if operation not in ("settle", "snooze"):
        return ""
    pending = worker.terminal.pending_interactions
    if any(row["kind"] != "question" for row in pending):
        return "answer the pending approval first"
    if pending and (
        operation == "settle"
        or any(row.get("work_id") and row["work_id"] != worker.provider.root_id for row in pending)
    ):
        return "answer the pending question first"
    queued = [entry for _, entry in worker.inputs.queued() if entry["state"] == "queued"]
    limit = worker.provider.attention
    held = bool(limit and limit["kind"] == "usage_limit" and worker.inputs.data.get("queue_paused"))
    # A workflow step creates a system prompt. Only notifications and delegated
    # completions are exempt from the snooze queue guard; neither is a workflow prompt.
    if any(operation == "snooze" or not e.get("automatic") for e in queued) and (
        operation == "settle" or not held
    ):
        return "send or remove the queued message first"
    if operation == "snooze":
        return ""
    if worker.provider.busy() or worker.turn or worker.steering or worker.tty_submission:
        return "the turn is still running"
    if worker.provider.input_blocked() or worker.session_background_work():
        return "this session still owns running work"
    if worker.editor.editor.get("pending") or any(
        e["state"] in ("unknown", "claimed") for e in worker.inputs.entries.values()
    ):
        return "an earlier action is still unconfirmed"
    return ""


def change(
    db: sqlite3.Connection,
    thread: str,
    ident: str,
    request: dict[str, Any],
    worker: Worker | None = None,
    *,
    blocked: str = "",
) -> dict[str, Any]:
    """Called under the host writer gate and, when attached, on its worker event loop."""
    encoded = json.dumps(request, sort_keys=True)
    operation = request["operation"]
    now = _now()
    with db:
        db.execute("BEGIN IMMEDIATE")
        prior = db.execute(
            "SELECT request,result FROM lifecycle_receipts WHERE id=?", (ident,)
        ).fetchone()
        if prior:
            return json.loads(prior[1]) if encoded == prior[0] else {"state": "conflict"}
        state = _state(db)
        result: dict[str, Any] = {"id": ident, "thread": thread, "state": "applied"}
        if expected := request.get("expectedLatestRunId"):
            latest = db.execute(
                """SELECT turn FROM messages WHERE role='user'
                   GROUP BY session,turn ORDER BY min(sequence) DESC LIMIT 1"""
            ).fetchone()
            if not latest or latest[0] != expected:
                blocked = "the latest turn changed"
        if not blocked and worker is not None:
            blocked = _blocker(worker, operation)
        until = ""
        if operation == "snooze":
            when = datetime.fromisoformat(request["until"])
            if when.tzinfo is None:
                raise ValueError("wake time needs a timezone")
            until = when.astimezone(UTC).isoformat(timespec="microseconds")
            if until <= now:
                blocked = "choose a wake time in the future"
        if blocked:
            result.update(state="refused", reason=blocked)
        elif operation == "settle":
            state.setdefault("settledAt", now)
            for key in (
                "unsettledAt",
                "snoozedAt",
                "snoozedUntil",
                "questions",
                "raised",
                "requestAt",
            ):
                state.pop(key, None)
            if worker is not None:
                state["editor"] = {
                    "id": ident,
                    "draft": {
                        k: worker.editor.editor[k]
                        for k in ("segments", "caret", "threadReferences")
                        if k in worker.editor.editor
                    },
                }
        elif operation == "unsettle":
            state.pop("settledAt", None)
            state.setdefault("unsettledAt", now)
        elif operation == "snooze":
            state.update(
                snoozedAt=now,
                snoozedUntil=until,
                questions=[p["id"] for p in worker.terminal.pending_interactions] if worker else [],
            )
            state.pop("raised", None)
            state.pop("requestAt", None)
        elif operation == "unsnooze":
            if state.pop("snoozedUntil", None):
                state["lastSnoozeWakeAt"] = now
            for key in ("snoozedAt", "questions", "raised", "requestAt"):
                state.pop(key, None)
        else:
            raise ValueError("unknown app lifecycle operation")
        _save(db, state)
        result["lifecycle"] = _public(state, now)
        db.execute(
            "INSERT INTO lifecycle_receipts VALUES (?,?,?)", (ident, encoded, json.dumps(result))
        )
    if not blocked and operation == "settle" and worker is not None:
        if history := worker.conversation.history:
            history.mark_empty()
        worker.retiring = ident
        for key, entry in worker.inputs.queued():
            if entry.get("automatic") and entry["state"] == "queued":
                worker.inputs.settle(key, "refused", reason="conversation_settled")
    return result
