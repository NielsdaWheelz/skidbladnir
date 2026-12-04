"""Visibility and explicit settlement of a saved app conversation."""

from __future__ import annotations

import hashlib
import json
import socket
import sqlite3
from contextlib import closing
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import TYPE_CHECKING, Any

from ._app_history import AppHistory, _path, open_history
from ._question_files import prompt_files
from ._question_history import QuestionFiles
from ._worker_review import ReviewInputs

if TYPE_CHECKING:
    from .worker import Worker


def _now() -> str:
    return datetime.now(UTC).isoformat(timespec="microseconds")


def _state(db: sqlite3.Connection) -> dict[str, Any]:
    record = db.execute("SELECT body FROM lifecycle WHERE slot=1").fetchone()
    return json.loads(record[0]) if record else {}


def _save(db: sqlite3.Connection, state: dict[str, Any]) -> None:
    db.execute("INSERT OR REPLACE INTO lifecycle VALUES (1,?)", (json.dumps(state),))


def _saved_state(results: Path, environment: str, thread: str) -> dict[str, Any]:
    with closing(open_history(_path(results, thread))) as db:
        if db.execute("SELECT environment,thread FROM app").fetchall() != [(environment, thread)]:
            raise ValueError("different app archive owner")
        return _state(db)


def _parent_archive(
    db: sqlite3.Connection, owner: dict[str, Any] | None, state: dict[str, Any]
) -> str:
    results = Path(db.execute("PRAGMA database_list").fetchone()[2]).parent
    return parent_archive(results, owner, state)


def parent_archive(results: Path, owner: dict[str, Any] | None, state: dict[str, Any]) -> str:
    if not owner or not owner.get("side") or not owner.get("parent"):
        return ""
    parent = _saved_state(results, owner["environment"], owner["parent"])
    return inherited_archive(owner["thread"], state, parent)


def inherited_archive(thread: str, state: dict[str, Any], parent: dict[str, Any]) -> str:
    if thread in parent.get("deletedSides", ()):
        return "deleted"
    archive_id = parent.get("archiveId", "")
    if archive_id != state.get("restoredParent") and thread in parent.get(
        "followingSides", ()
    ):
        return archive_id
    return ""


def _public(state: dict[str, Any], now: str) -> dict[str, str]:
    value = {
        key: state[key]
        for key in ("title", "settledAt", "unsettledAt", "snoozedAt", "snoozedUntil", "lastSnoozeWakeAt")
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
    if state.get("deletedAt"):
        return {"state": "deleted"}
    if state.get("archivedAt"):
        value["state"] = "archived"
    return value


def settlement_snapshot(
    db: sqlite3.Connection, row: dict[str, Any], state: dict[str, Any], now: str
) -> dict[str, str] | None:
    from ._pull_watch import holding

    public = _public(state, now)
    if (
        holding(state)
        or public["state"] != "active"
        or state.get("autoSettleDisabled")
        or state.get("manualActive")
        or state.get("pinnedAt")
        or state.get("phase") in ("running", "disconnected")
        or state.get("pendingInteraction")
        or row.get("closedReason")
        or _parent_archive(db, row, state)
    ):
        return None
    # Older visits have no recorded provider completion time. Their last database
    # write is a conservative floor on inactivity, including the last completion.
    activity = max(state.get("activityAt", ""), state.get("latestRunCompletedAt", ""))
    if not activity:
        path = Path(db.execute("PRAGMA database_list").fetchone()[2])
        activity = datetime.fromtimestamp(max(row["updated"], path.stat().st_mtime), UTC).isoformat(
            timespec="microseconds"
        )
    user = state.get("resumingAt") or datetime.fromtimestamp(
        row.get("userAt") or row["updated"], UTC
    ).isoformat(timespec="microseconds")
    wake = max(state.get("lastSnoozeWakeAt", ""), public.get("wokeAt", ""))
    return {"activity": activity, "resuming": user, "idle": max(activity, wake)}


def dismissed_resume_compaction(db: sqlite3.Connection) -> bool:
    return _state(db).get("dismissedResumeCompaction") is True


def dismiss_resume_compaction(db: sqlite3.Connection) -> None:
    with db:
        db.execute("BEGIN IMMEDIATE")
        state = _state(db)
        state["dismissedResumeCompaction"] = True
        _save(db, state)


def _latest(db: sqlite3.Connection) -> str:
    row = db.execute(
        """SELECT turn FROM messages WHERE role IN ('user','assistant')
           GROUP BY session,turn ORDER BY min(sequence) DESC LIMIT 1"""
    ).fetchone()
    return row[0] if row else ""


def _completed_revision(state: dict[str, Any]) -> str:
    if state.get("phase") not in ("answered", "failed", "interrupted"):
        return ""
    # A provider switch or a newer explicit mark must fence an older displayed page.
    identity = [state["lastNative"], state["lastRun"], state.get("latestRunCompletedAt"), state.get("unreadMark")]
    return hashlib.sha256(json.dumps(identity).encode()).hexdigest()


def status(
    db: sqlite3.Connection, owner: dict[str, Any] | None = None, *, saved: bool = False
) -> dict[str, Any]:
    now = _now()
    state = _state(db)
    result: dict[str, Any] = _public(state, now)
    inherited = _parent_archive(db, owner, state)
    if result["state"] == "deleted" or inherited == "deleted":
        return {"state": "deleted", "observedAt": now}
    if inherited:
        result["state"] = "archived"
    if state.get("autoSettleDisabled"):
        result["autoSettleDisabled"] = True
    for key in ("pinOrderKey", "activeOrderKey"):
        if state.get(key):
            result[key] = state[key]
    if saved and state.get("pinnedAt"):
        result["pinnedAt"] = state["pinnedAt"]
    failure = state.get("usageLimit")
    if (
        owner
        and failure
        and failure["runId"] == state.get("lastRun")
        and (failure["provider"], failure["account"], failure["nativeThread"])
        == (owner.get("provider"), owner.get("account"), owner.get("native"))
    ):
        result["usageLimit"] = dict(failure)
        if "requestId" in failure and state.get("limitRecoveryOrigin") != [owner.get("profile"), owner.get("cwd")]:
            for key in ("requestId", "retryId", "recoveryState"):
                result["usageLimit"].pop(key, None)
        if state.get("limitSnooze") == failure["runId"] and result["state"] == "snoozed":
            result["usageLimit"]["snoozed"] = True
    if revision := _completed_revision(state):
        result["completedRevision"] = revision
        result["read"] = state.get("visitedRevision") == revision
    result["observedAt"] = now
    if latest := state.get("lastRun") or _latest(db):
        result["latestRunId"] = latest
    requests = state.get("triageRequests", [])
    phase = state.get("phase", "")
    count = db.execute("SELECT count(*) FROM messages").fetchone()[0]
    seen = [result.get("latestRunId"), phase, count, requests, state.get("triageWork"), result["state"] == "archived",
            *[state.get(k) for k in ("settledAt", "unsettledAt", "snoozedAt", "snoozedUntil", "pinnedAt")]]
    result["triageStamp"] = hashlib.sha256(json.dumps(seen).encode()).hexdigest()
    eligible = result["state"] not in ("archived", "settled") and not state.get("triageWork")
    result["canQueueSettle"] = eligible and not requests and phase not in ("running", "disconnected")
    result["canQueueSnooze"] = eligible and all(row[1] == "question" and not any(row[2:]) for row in requests)
    return result


def _purge_content(db: sqlite3.Connection) -> None:
    # Native journals, fork copies, durable action/result bindings and file owners remain independent.
    for table in ("messages", "details", "figure_bytes", "published_html", "mcp_apps", "prompt_sources", "fork_items", "issue_links",
                  "conversation_modes", "pending_modes", "empty_visit_settings"):
        db.execute(f"DELETE FROM {table}")
    db.execute("DELETE FROM lifecycle_receipts WHERE request='pullWatchEvent'")
    db.execute("UPDATE authored SET body='' WHERE body!=''")
    db.execute("UPDATE handoffs SET editor='{}' WHERE editor!='{}'")


def _purge_deleted(results: Path, environment: str, receipt: dict[str, Any]) -> None:
    """The parent tombstone commits the group. Retrying its receipt finishes interrupted cleanup."""
    for thread in (receipt["thread"], *(s["thread"] for s in receipt.get("sideChats", ()))):
        path = _path(results, thread)
        if not path.exists():
            continue
        with closing(open_history(path, (environment, thread))) as db, db:
            db.execute("BEGIN IMMEDIATE")
            if db.execute("SELECT environment,thread FROM app").fetchall() != [(environment, thread)]:
                raise ValueError("different app history owner")
            state = _state(db)
            if state.get("contentPurged"):
                continue
            from . import _thread_title

            state.setdefault("deletedAt",receipt["lifecycle"]["observedAt"])
            _thread_title.cancel(db, state, None, "the conversation was deleted")
            _purge_content(db)
            keep = {k: state[k] for k in ("deletedAt", "deletedSides", "archiveInputs", "cancelledInputs") if k in state}
            _save(db, dict(keep, contentPurged=True))


def writer_closed(worker: Worker) -> None:
    if worker.retiring and (history := worker.conversation.history):
        state = _state(history.db)
        if state.get("deletedAt") or (
            state.get("parkedArchive", {}).get("id") == worker.retiring
            and _parent_archive(history.db, worker.conversation.row, state) == "deleted"
        ):
            # The last native callbacks have drained. They may have projected one final item.
            with history.db:
                _purge_content(history.db)


def read(
    results: Path,
    row: dict[str, Any],
    ident: str = "",
    match: dict[str, Any] | None = None,
    cancelled: tuple[str, str] | None = None,
) -> dict[str, Any]:
    path = _path(results, row["thread"])
    with closing(open_history(path)) as db:
        if db.execute("SELECT environment,thread FROM app").fetchall() != [
            (row["environment"], row["thread"])
        ]:
            raise ValueError("app lifecycle changed scope")
        if cancelled:
            ledger, action = cancelled
            state = _state(db)
            record = state.get("archiveInputs", {}).get(ledger, {}).get(action)
            if record is None and row.get("side") and row.get("parent"):
                parent = _saved_state(results, row["environment"], row["parent"])
                record = parent.get("archiveInputs", {}).get(ledger, {}).get(action)
            if record is not None:
                if record.get("actual_root") and record.get("accepted_item"):
                    _seal_archived_result(results, action, record)
                return {"reason": "conversation_deleted" if record.get("deleted") else "conversation_archived", "digest": record.get("request_digest", ""),
                        "epoch": record.get("epoch", ""), "root": record.get("actual_root", "")}
            settled = action in state.get("cancelledInputs", {}).get(ledger, ())
            return {"reason": "conversation_settled" if settled else ""}
        if ident:
            r = db.execute(
                "SELECT request,result FROM lifecycle_receipts WHERE id=?", (ident,)
            ).fetchone()
            if r is None:
                return {"state": "missing"}
            if match is not None and json.loads(r[0]) != match:
                return {"state": "conflict"}
            result = json.loads(r[1])
            if result.get("state") == "applied" and json.loads(r[0]).get("operation") == "delete":
                _purge_deleted(results, row["environment"], result)
            return result
        return status(db, row, saved=True)


def queued_work(db: sqlite3.Connection, ledger: ReviewInputs) -> None:
    if db.in_transaction:
        return
    work = None
    for entry in ledger.entries.values():
        if entry.get("automatic") or entry.get("accepted_item"):
            continue
        phase = entry["state"]
        if phase in ("claimed", "unknown") and entry.get("input_mode"):
            work = "preparing"
            break
        if phase == "queued" and (entry.get("input_mode") or entry.get("queued")):
            work = "queued"
    with db:
        state = _state(db)
        if state.get("triageWork") != work:
            if work:
                state["triageWork"] = work
            else:
                state.pop("triageWork", None)
            _save(db, state)


def prompts(db: sqlite3.Connection, pending: list[dict[str, Any]], root: str | None) -> None:
    """An existing root question can be snoozed. Any outstanding child request needs attention."""
    with db:
        db.execute("BEGIN IMMEDIATE")
        state = _state(db)
        requests = sorted([[row.get("request_id") or row["id"], row["kind"],
                            bool(row.get("work_id") and row["work_id"] != root)] for row in pending])
        if requests != state.get("triageRequests", []) or bool(pending) != bool(state.get("pendingInteraction")):
            state["triageRequests"] = requests
            state["pendingInteraction"] = bool(pending)
            _save(db, state)
        if "snoozedUntil" not in state:
            return
        acknowledged = state.get("questions", [])
        raised = sorted(
            (row.get("request_id") or row["id"])
            for row in pending
            if row["kind"] != "question"
            or row.get("work_id")
            and row["work_id"] != root
            or (row.get("request_id") or row["id"]) not in acknowledged
        )
        if raised == state.get("raised", []):
            return
        state["raised"] = raised
        if raised:
            state["requestAt"] = _now()
        else:
            state.pop("requestAt", None)
        _save(db, state)


def native_run(
    history: AppHistory, native: str, root: str, phase: str, limit: str, reset: int | None
) -> None:
    """Record the live root edge once, including turns the provider starts itself."""
    db = history.db
    with db:
        db.execute("BEGIN IMMEDIATE")
        state = _state(db)
        same = state.get("lastNative") == native and state.get("lastRun") == root
        if same and (state.get("phase") == phase or phase == "running"):
            return
        if (
            not same
            and phase != "running"
            and state.get("lastNative") == native
            and state.get("phase") == "running"
        ):
            return  # A late completion cannot replace the newer foreground root.
        state.update(lastNative=native, lastRun=root, phase=phase, activityAt=_now())
        if phase in ("answered", "failed", "interrupted"):
            state["latestRunCompletedAt"] = _now()
        else:
            state.pop("latestRunCompletedAt", None)
        state["limited"] = phase == "failed" and limit in ("rate_limited", "quota_exhausted")
        if state["limited"]:
            stopped = datetime.now(UTC)
            provider, account = db.execute(
                "SELECT provider,account FROM sessions WHERE id=?", (history.session,)
            ).fetchone()
            failure = {
                "provider": provider,
                "account": account,
                "nativeThread": native,
                "runId": root,
                "reason": limit,
                "stoppedAt": stopped.isoformat(timespec="microseconds"),
            }
            if type(reset) is int and stopped.timestamp() < reset < 253402300800:
                failure["resetsAt"] = datetime.fromtimestamp(reset, UTC).isoformat(
                    timespec="microseconds"
                )
            state["usageLimit"] = failure
        else:
            state.pop("usageLimit", None)
        if state.get("snoozedUntil") and phase in ("failed", "disconnected"):
            state["failedAt"] = _now()
        else:
            state.pop("failedAt", None)
        _save(db, state)


def mark_sent(state: dict[str, Any], *, scheduled: bool) -> None:
    state["activityAt"] = _now()
    if not scheduled:
        state["resumingAt"] = state["activityAt"]
    state.pop("manualActive", None)
    if state.pop("settledAt", None):
        state["unsettledAt"] = _now()
        state.get("triageUndo", {}).pop("settle", None)
    if not scheduled:
        state.get("triageUndo", {}).pop("snooze", None)
        for key in (
            "snoozedAt",
            "snoozedUntil",
            "limitSnooze",
            "questions",
            "raised",
            "requestAt",
        ):
            state.pop(key, None)


def sent(db: sqlite3.Connection, *, scheduled: bool) -> None:
    with db:
        db.execute("BEGIN IMMEDIATE")
        state = _state(db)
        mark_sent(state, scheduled=scheduled)
        _save(db, state)


def dormant_ledgers(results: Path, owner: dict[str, Any]) -> list[ReviewInputs]:
    """The manager has verified that this provider visit has no remaining writer."""
    ledgers = []
    replacements, _ = AppHistory.context_visits(results, owner["thread"])
    for path in results.glob("managed-*.identity.json"):
        row = json.loads(path.read_bytes())
        if any(
            row[key] != owner[key]
            for key in ("environment", "thread", "provider", "account", "cwd")
        ):
            continue
        if replacements.get(row["native"], row["native"]) != owner["native"]:
            continue
        ledger = path.with_name(path.name.removesuffix(".identity.json") + ".json")
        if not ledger.exists():
            continue  # A visit can end between binding its identity and accepting its first input.
        native = json.loads(ledger.read_bytes())["nativeThread"]
        if replacements.get(native, native) != owner["native"]:
            raise ValueError("dormant input belongs to a different native visit")
        ledgers.append(
            ReviewInputs(
                ledger,
                owner["thread"],
                lambda: None,
                account=owner["account"],
                native_thread=native,
                recover=False,
            )
        )
    return ledgers


def _archive_inputs(ledger: ReviewInputs, active: str | None) -> dict[str, dict]:
    # The worker holds its event loop here. Dispatch is recorded before native I/O.
    inputs = {}
    for action, entry in ledger.entries.items():
        preparing = (
            (entry.get("input_mode") and entry["state"] in ("claimed", "queued")
             or entry.get("queued") and entry["state"] == "queued")
            and not (entry.get("start_dispatched") or entry.get("steer_root") or entry.get("goal_dispatched") or entry.get("accepted_item"))
        )
        admitted = (
            active and entry.get("actual_root") == active and entry.get("accepted_item")
            and entry["state"] in ("accepted", "steered") and entry.get("want_result")
            and not (ledger.path.parent / f"review-{action}.result").exists()
        )
        if preparing or admitted:
            inputs[action] = {key: entry[key] for key in (
                "action_id", "request_digest", "thread", "epoch", "actual_root", "accepted_item",
            ) if key in entry}
    return {ledger.path.name: inputs} if inputs else {}


def _seal_archived_result(results: Path, ident: str, entry: dict[str, Any]) -> None:
    from .worker import Outcome, _seal

    path = results / f"review-{ident}.result"
    if not path.exists():
        reason = "provider_detached_by_delete" if entry.get("deleted") else "provider_detached_by_archive"
        _seal(path, Outcome("interrupted", reason), entry)


def _archive_ledger(ledger: ReviewInputs, inputs: dict[str, dict]) -> None:
    for ident, bound in inputs.get(ledger.path.name, {}).items():
        entry = ledger.entries.get(ident)
        if not entry or any(entry.get(k) != v for k, v in bound.items() if k != "deleted"):
            continue
        if bound.get("actual_root"):
            _seal_archived_result(ledger.path.parent, ident, bound)
        elif not (entry.get("accepted_item") or entry.get("start_dispatched") or entry.get("steer_root") or entry.get("goal_dispatched")) and (
            entry["state"] in ("claimed", "queued") or entry.get("reason") == "not_dispatched"
        ):
            staged = entry.get("attachment_input", {})
            if any(prompt_files(staged)):
                QuestionFiles(ledger.path.parent, ledger.account).abandon(staged["thread"], staged["action_id"])
            reason = "cancelled_before_dispatch_by_delete" if bound.get("deleted") else "cancelled_before_dispatch_by_archive"
            ledger.settle(ident, "interrupted", reason=reason)


def _apply_archives(results: Path, row: dict, state: dict, ledgers: list[ReviewInputs]) -> None:
    parent = _saved_state(results, row["environment"], row["parent"]) if row.get("side") else {}
    for ledger in ledgers:
        _archive_ledger(ledger, state.get("archiveInputs", {}))
        _archive_ledger(ledger, parent.get("archiveInputs", {}))


def _cancel_recorded(state: dict[str, Any], ledgers: list[ReviewInputs]) -> None:
    for ledger in ledgers:
        for ident in state.get("cancelledInputs", {}).get(ledger.path.name, ()):
            entry = ledger.entries.get(ident)
            if (
                entry
                and entry.get("automatic")
                and entry["state"] == "queued"
                and not entry.get("accepted_item")
            ):
                ledger.settle(ident, "refused", reason="conversation_settled")


def restore(db: sqlite3.Connection, worker: Worker) -> None:
    """Copy a parked editor once per settled visit. Preserve its unsent content."""
    from ._archived_draft import visit

    with db:
        db.execute("BEGIN IMMEDIATE")
        state = _state(db)
        _cancel_recorded(state, [worker.inputs])
        _apply_archives(worker.results, worker.conversation.row, state, [worker.inputs])
        parked = state.get("editor")
        if parked is None:
            return
        if parked.get("owner") != visit(worker.conversation.row):
            return
        restore_id = parked.get("editRevision", parked["id"])
        if worker.inputs.data.get("restored_settlement") != restore_id:
            worker.editor.editor.update(
                parked["draft"], revision=worker.editor.editor["revision"] + 1
            )
            worker.inputs.data["restored_settlement"] = restore_id
            worker.inputs.save()
        del state["editor"]
        _save(db, state)


def _queue_blocks(ledger: ReviewInputs, operation: str, held: bool) -> bool:
    # Scheduled and workflow inputs are cancelled at settlement. A workflow prompt
    # still counts as a queued message when the user asks to snooze.
    return any(
        e["state"] == "queued"
        and (
            operation == "snooze"
            and not held
            or operation == "settle"
            and not e.get("automatic")
        )
        for _, e in ledger.queued()
    )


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
    limit = worker.provider.attention
    history = worker.conversation.history
    state = _state(history.db) if limit and history else {}
    held = bool(
        limit
        and limit["kind"] == "usage_limit"
        and state.get("limited")
        and state.get("lastNative") == worker.provider.thread_id
        and worker.inputs.data.get("queue_paused")
    )
    if _queue_blocks(worker.inputs, operation, held):
        return "send or remove the queued message first"
    if operation == "snooze":
        return ""
    if worker.provider.busy() or worker.turn or worker.steering or worker.tty_submission:
        return "the turn is still running"
    if worker.provider.input_blocked() or worker.session_background_work():
        return "this session still owns running work"
    if worker.pending_work or any(
        entry.get("want_result")
        and entry["state"] in ("accepted", "steered")
        and not (worker.results / f"review-{ident}.result").exists()
        for ident, entry in worker.inputs.entries.items()
    ):
        return "a requested result is still being saved"
    if worker.editor.editor.get("pending") or any(
        e["state"] in ("unknown", "claimed") for e in worker.inputs.entries.values()
    ):
        return "an earlier action is still unconfirmed"
    return ""


def _park(worker: Worker, state: dict[str, Any], ident: str) -> None:
    from ._archived_draft import saved_content, visit

    state["editor"] = {
        "id": ident + ":" + worker.editor.epoch,
        "owner": visit(worker.conversation.row),
        "draft": saved_content(worker.editor.editor),
    }


def park_side(worker: Worker, ident: str) -> dict[str, Any]:
    history = worker.conversation.history
    if history is None:
        return {"state": "kept", "reason": "the side chat has no bound app history"}
    if worker.retiring == ident:
        return {"state": "parked"}
    reason = _blocker(worker, "archive")
    if reason:
        return {"state": "kept", "reason": reason}
    # The parent owns visibility. Closing this writer before the parent's commit
    # leaves a recoverable draft even if the host exits between the two.
    with history.db:
        history.db.execute("BEGIN IMMEDIATE")
        state = _state(history.db)
        _park(worker, state, ident)
        state["parkedArchive"] = {"id": ident, "inputs": _archive_inputs(worker.inputs, worker.provider.root_id)}
        _save(history.db, state)
    history.mark_empty(worker.reopen_settings)
    worker.parked_archive_inputs = set(state["parkedArchive"]["inputs"].get(worker.inputs.path.name, {}))
    worker.retiring = ident
    return {"state": "parked"}


def _archive_sides(
    results: Path, owner: dict[str, Any], ident: str, sides: list[dict], *, deleting: bool
) -> tuple[list[str], list[dict], dict[str, dict]]:
    from ._conversations import _records

    following, outcomes = [], []
    inputs: dict[str, dict] = {}
    records = _records(results, owner["environment"]) if sides else []
    for side in sides:
        child = side["thread"]
        row = next(
            (
                r
                for r in records
                if r["thread"] == child
                and r["parent"] == owner["thread"]
                and r["side"]
                and r["account"] == side["account"]
                and r["native"] == side["native"]
                and not r.get("closedReason")
            ),
            None,
        )
        if row is None:
            raise ValueError("attached side chat changed")
        state = _saved_state(results, owner["environment"], child)
        outcome = {"thread": child, "state": _public(state, _now())["state"]}
        if not deleting and state.get("archivedAt"):
            outcome["reason"] = "already archived"
        elif not deleting and side.get("delegating"):
            outcome["reason"] = "this conversation has running delegated tasks"
        elif (parked := state.get("parkedArchive", {})).get("id") == ident:
            inputs.update(parked["inputs"])
        elif not side.get("socket"):
            for ledger in dormant_ledgers(results, row):
                inputs.update(_archive_inputs(ledger, None))
        outcomes.append(outcome)

    # Resolve all relationships and dormant ledgers before asking a live writer to park.
    for side, outcome in zip(sides, outcomes, strict=True):
        child = side["thread"]
        path = side.get("socket")
        if path and "reason" not in outcome:
            try:
                with socket.socket(socket.AF_UNIX) as sock:
                    sock.settimeout(3)
                    sock.connect(path)
                    req = dict(
                        op="park-side",
                        parent=owner["thread"],
                        thread=child,
                        account=side["account"],
                        native=side["native"],
                        id=ident,
                    )
                    sock.sendall(json.dumps(req).encode() + b"\n")
                    with sock.makefile("rb") as stream:
                        reply = json.loads(stream.readline(8192))
                if (
                    reply.get("thread") != child
                    or reply.get("id") != ident
                    or reply.get("state") not in ("kept", "parked")
                ):
                    raise ValueError("side chat parking unconfirmed")
                if reply["state"] == "kept":
                    outcome["reason"] = reply["reason"]
            except (OSError, ValueError):
                pass
            if "reason" not in outcome:
                parked = _saved_state(results, owner["environment"], child).get("parkedArchive", {})
                if parked.get("id") == ident:
                    inputs.update(parked["inputs"])
                else:
                    outcome["reason"] = "the side chat did not confirm closure"
        if "reason" not in outcome:
            following.append(child)
            outcome["state"] = "deleted" if deleting else "archived"
    return following, outcomes, inputs


def change(
    db: sqlite3.Connection,
    owner: dict[str, Any],
    ident: str,
    request: dict[str, Any],
    worker: Worker | None = None,
    *,
    blocked: str = "",
    dormant: list[ReviewInputs] | None = None,
    auto: dict[str, str] | None = None,
    sides: list[dict] | None = None,
) -> dict[str, Any]:
    """Called under the host writer gate and, when attached, on its worker event loop."""
    encoded = json.dumps(request, sort_keys=True)
    operation = request["operation"]
    ledgers = [worker.inputs] if worker is not None else dormant or []
    inputs: dict[str, dict] = {}
    directory = Path(db.execute("PRAGMA database_list").fetchone()[2]).parent
    now = _now()
    with db:
        db.execute("BEGIN IMMEDIATE")
        prior = db.execute(
            "SELECT request,result FROM lifecycle_receipts WHERE id=?", (ident,)
        ).fetchone()
        if prior:
            return json.loads(prior[1]) if encoded == prior[0] else {"state": "conflict"}
        state = _state(db)
        result: dict[str, Any] = {"id": ident, "thread": owner["thread"], "state": "applied"}
        if (expected := request.get("expectedLatestRunId")) and expected != (
            state.get("lastRun") or _latest(db)
        ):
            blocked = "the latest turn changed"
        revision = _completed_revision(state)
        if operation in ("mark-read", "mark-unread"):
            if not revision:
                blocked = "the latest turn has not completed"
            elif request.get("completedRevision", revision) != revision:
                blocked = "the displayed completion changed"
        if stamp := request.get("expectedTriage"):
            current = status(db, owner, saved=True)
            if stamp != current["triageStamp"] or not current[
                "canQueueSettle" if operation == "settle" else "canQueueSnooze"
            ]:
                blocked = "the conversation changed before sync"
        undo = state.get("triageUndo", {})
        inverse = {"unsettle": "settle", "unsnooze": "snooze", "restore": "archive", "pin": "unpin"}
        prior_action = undo.get(inverse.get(operation, ""), {})
        undo_id = request.get("undoOf")
        if undo_id and prior_action.get("id") != undo_id:
            blocked = "a newer conversation action superseded undo"
        previous = {k: state[k] for k in ("unsettledAt", "pinnedAt", "pinOrderKey", "activeOrderKey",
                                           "snoozedUntil", "snoozedAt", "questions", "limitSnooze") if k in state}
        if selection := request.get("selection"):
            if any(owner.get(key) != selection.get(key) for key in ("profile", "account", "cwd")):
                blocked = "the selected provider visit changed"
        field = "pinOrderKey" if operation == "reorder-pinned" else "activeOrderKey"
        if operation in ("reorder-pinned", "reorder-active"):
            if (_public(state, now)["state"] != "active" or bool(state.get("pinnedAt")) != (field == "pinOrderKey")
                or state.get(field, "") != request.get("previousOrderKey", "")):
                blocked = "the conversation order changed"
        parent_archive = _parent_archive(db, owner, state)
        archived = bool(state.get("archivedAt") or parent_archive)
        if state.get("deletedAt") or parent_archive == "deleted":
            blocked = "this app conversation was deleted"
        if not blocked:
            if archived and operation == "archive":
                blocked = "the conversation is already archived"
            elif not archived and operation == "restore":
                blocked = "the conversation is already active"
            elif archived and operation not in ("restore", "delete"):
                blocked = "restore the archived conversation first"
        if not blocked and worker is not None:
            blocked = _blocker(worker, operation)
        elif not blocked and operation in ("settle", "archive", "delete", "snooze"):
            _cancel_recorded(state, ledgers)
            _apply_archives(directory, owner, state, ledgers)
            for ledger in ledgers:
                held = (
                    state.get("limited")
                    and state.get("lastNative") == ledger.data["nativeThread"]
                    and ledger.data.get("queue_paused")
                )
                if _queue_blocks(ledger, operation, bool(held)):
                    blocked = "send or remove the queued message first"
                    break
                if operation not in ("archive", "delete") and (ledger.editor.get("pending") or any(
                    e["state"] in ("claimed", "unknown") for e in ledger.entries.values()
                )):
                    blocked = "reopen the conversation to check its unconfirmed input"
                    break
            if (
                not blocked
                and operation == "settle"
                and state.get("phase") in ("running", "disconnected")
            ):
                blocked = "reopen the conversation to check the unfinished turn"
        if auto is not None:
            snapshot = settlement_snapshot(db, owner, state, now)
            if (
                operation != "settle"
                or snapshot is None
                or any(auto.get(k) != v for k, v in snapshot.items())
                or auto.get("settledAt") not in (snapshot["activity"], snapshot["idle"])
            ):
                blocked = "the conversation changed before automatic settlement"
            if any(ledger.queued() for ledger in ledgers):
                blocked = "queued work needs this conversation"
            if blocked:
                # A later sweep can reconsider the same thread when the blocker clears.
                return {
                    **result,
                    "state": "refused",
                    "reason": blocked,
                    "lifecycle": status(db, owner, saved=True),
                }
        until = ""
        if operation == "snooze":
            when = datetime.fromisoformat(request["until"])
            if when.tzinfo is None:
                raise ValueError("wake time needs a timezone")
            until = when.astimezone(UTC).isoformat(timespec="microseconds")
            if until <= now:
                blocked = "choose a wake time in the future"
        deletion = None
        if not blocked and operation == "delete":
            deletion = _archive_sides(directory, owner, ident, sides or [], deleting=True)
            if len(deletion[0]) != len(deletion[1]):
                kept = [r["thread"] for r in deletion[1] if r.get("reason")]
                blocked = "could not close attached side chats: " + ", ".join(kept)
        from . import _usage_recovery

        if operation in ("usage.schedule", "usage.cancel"):
            offers = _usage_recovery.controls(worker, status(db, owner))[1] if worker else []
            if not any(o["operation"] == operation and o["target"] == request.get("limitTarget") for o in offers):
                blocked = "usage_limit_changed"
        if blocked:
            result.update(state="refused", reason=blocked)
        elif operation in ("usage.schedule", "usage.cancel"):
            if operation == "usage.schedule":
                state["limitRecoveryOrigin"] = [owner["profile"], owner["cwd"]]
            _usage_recovery.change(state["usageLimit"], operation, ident)
        elif operation in ("reorder-active", "reorder-pinned"):
            state[field] = request["orderKey"]
            if field == "pinOrderKey":
                undo.pop("unpin", None)
        elif operation == "settle":
            db.execute(
                """UPDATE messages SET source=json_set(source,'$.messageQuestion.status','dismissed')
                   WHERE kind='agentMessage' AND origin='live' AND json_type(source,'$.messageQuestion')='object'
                   AND json_extract(source,'$.messageQuestion.status') IS NULL"""
            )
            state.pop("activeOrderKey", None)
            state.pop("pinOrderKey", None)
            state.pop("pinnedAt", None)
            if not state.get("settledAt"):
                from ._project_action_runs import settlement_selection

                state["settledAt"] = auto["settledAt"] if auto is not None else now
                state["projectSettlement"] = {"id": ident, **settlement_selection(directory, owner)}
            for key in (
                "unsettledAt",
                "snoozedAt",
                "snoozedUntil",
                "limitSnooze",
                "questions",
                "raised",
                "requestAt",
            ):
                state.pop(key, None)
            for ledger in ledgers:
                discard = [
                    key
                    for key, e in ledger.queued()
                    if e.get("automatic") and e["state"] == "queued"
                ]
                if discard:
                    recorded = state.setdefault("cancelledInputs", {})
                    recorded[ledger.path.name] = list(
                        dict.fromkeys([*recorded.get(ledger.path.name, ()), *discard])
                    )
        elif operation in ("archive", "delete"):
            deleting = operation == "delete"
            following, outcomes, inputs = deletion or _archive_sides(directory, owner, ident, sides or [], deleting=False)
            for ledger in ledgers:
                inputs.update(_archive_inputs(ledger, worker.provider.root_id if worker else None))
            if deleting:
                for actions in inputs.values():
                    for action in actions.values():
                        action["deleted"] = True
            recorded = state.setdefault("archiveInputs", {})
            for filename, actions in inputs.items():
                recorded.setdefault(filename, {}).update(actions)
            from . import _thread_title

            if deleting:
                state.update(deletedAt=now, deletedSides=following)
            else:
                state.update(archivedAt=now, archiveId=ident)
                if outcomes:
                    state.update(followingSides=following, archiveSides=[r["thread"] for r in outcomes])
            _thread_title.cancel(db, state, owner, "the conversation was deleted" if deleting else "the conversation was archived")
            if outcomes:
                result["sideChats"] = outcomes
                if not deleting and (count := sum(row["state"] != "archived" for row in outcomes)):
                    result["reason"] = f"attached side chats left open: {count}"
        elif operation == "restore":
            state.pop("archivedAt", None)
            state.pop("archiveId", None)
            state.pop("followingSides", None)
            if children := state.pop("archiveSides", []):
                result["sideChats"] = [
                    {
                        "thread": child,
                        "state": _public(_saved_state(directory, owner["environment"], child), now)[
                            "state"
                        ],
                    }
                    for child in children
                ]
            if parent_archive:
                state["restoredParent"] = parent_archive
        elif operation == "pin":
            if "pinnedAt" not in state:
                from ._thread_order import between, stored_keys
                lowest = min(stored_keys(directory, owner["environment"], "pinOrderKey").values(), default="")
                if key := between("", lowest):
                    state["pinOrderKey"] = key
            state.setdefault("pinnedAt", now)
            if state.pop("settledAt", None):
                state["unsettledAt"] = now
                state["manualActive"] = True
            if state.pop("snoozedUntil", None):
                state["lastSnoozeWakeAt"] = now
            for key in ("snoozedAt", "limitSnooze", "questions", "raised", "requestAt"):
                state.pop(key, None)
        elif operation == "mark-read":
            state.update(visitedRevision=revision, lastVisitedAt=now)
        elif operation == "mark-unread":
            state["unreadMark"] = ident
            if completed := state.get("latestRunCompletedAt"):
                state["lastVisitedAt"] = (
                    datetime.fromisoformat(completed) - timedelta(milliseconds=1)
                ).isoformat(timespec="microseconds")
            else:
                state.pop("lastVisitedAt", None)
            if (wake := state.get("snoozedUntil")) and wake <= now:
                state["lastSnoozeWakeAt"] = wake
                for key in ("snoozedUntil", "snoozedAt", "limitSnooze", "questions", "raised", "requestAt"):
                    state.pop(key, None)
        elif operation == "unpin":
            state.pop("pinOrderKey", None)
            state.pop("pinnedAt", None)
        elif operation == "auto-settle-never":
            state["autoSettleDisabled"] = True
        elif operation == "auto-settle-follow":
            state.pop("autoSettleDisabled", None)
        elif operation == "unsettle":
            state["manualActive"] = True
            state.pop("settledAt", None)
            state.setdefault("unsettledAt", now)
        elif operation == "snooze":
            state.update(
                snoozedAt=now,
                snoozedUntil=until,
                questions=[
                    p.get("request_id") or p["id"] for p in worker.terminal.pending_interactions
                ]
                if worker
                else [],
            )
            state.pop("raised", None)
            state.pop("requestAt", None)
            if (
                expected
                and (failure := state.get("usageLimit"))
                and failure.get("resetsAt") == until
            ):
                state["limitSnooze"] = expected
            else:
                state.pop("limitSnooze", None)
        elif operation == "unsnooze":
            if state.pop("snoozedUntil", None):
                state["lastSnoozeWakeAt"] = now
            for key in ("snoozedAt", "limitSnooze", "questions", "raised", "requestAt"):
                state.pop(key, None)
        else:
            raise ValueError("unknown app lifecycle operation")
        if not blocked:
            if operation in ("settle", "archive", "delete") and state.get("usageLimit", {}).get("recoveryState") == "armed":
                state["usageLimit"]["recoveryState"] = "cancelled"
            if undo_id and operation in ("unsettle", "pin"):
                before = prior_action["previous"]
                fields = ["pinnedAt", "pinOrderKey"] if operation == "pin" or before.get("pinnedAt") else ["activeOrderKey"]
                if operation == "unsettle":
                    fields.append("unsettledAt")
                if before.get("snoozedUntil", "") > now:
                    fields.extend(("snoozedAt", "snoozedUntil", "questions", "limitSnooze"))
                for field in fields:
                    if field in before:
                        state[field] = before[field]
                    else:
                        state.pop(field, None)
            invalidated = {
                "settle": ("settle", "snooze", "unpin"), "unsettle": ("settle",),
                "pin": ("unpin", "settle", "snooze"), "unpin": ("unpin",),
                "snooze": ("snooze",), "unsnooze": ("snooze",),
                "archive": ("archive", "settle", "snooze", "unpin"), "restore": ("archive",),
            }
            for kind in invalidated.get(operation, ()):
                undo.pop(kind, None)
            if operation in ("settle", "snooze", "unpin", "archive"):
                undo[operation] = {"id": ident, "previous": previous}
            if undo:
                state["triageUndo"] = undo
            else:
                state.pop("triageUndo", None)
        closing_writer = worker if not blocked and operation in ("archive", "delete", "settle") else None
        if closing_writer is not None and operation != "delete":
            _park(closing_writer, state, ident)
        _save(db, state)
        result["lifecycle"] = status(db, owner, saved=True)
        db.execute(
            "INSERT INTO lifecycle_receipts VALUES (?,?,?)", (ident, encoded, json.dumps(result))
        )
    if closing_writer is not None:
        closing_writer.retiring = ident
        if operation != "delete" and (history := closing_writer.conversation.history):
            history.mark_empty(closing_writer.reopen_settings)
    if not blocked and operation in ("archive", "delete"):
        for entries in inputs.values():
            for action, binding in entries.items():
                if binding.get("actual_root") and binding.get("accepted_item"):
                    _seal_archived_result(directory, action, binding)
        for ledger in ledgers:
            _archive_ledger(ledger, inputs)
            if worker:
                for action in inputs.get(ledger.path.name, {}):
                    if event := worker.review_changed.get(action):
                        event.set()
    if not blocked and operation == "delete":
        _purge_deleted(directory, owner["environment"], result)
    if not blocked and operation == "settle":
        _cancel_recorded(state, ledgers)
    return result
