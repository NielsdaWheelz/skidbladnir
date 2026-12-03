"""Explicit recovery of a dated provider failure, scoped to one conversation and native visit."""

from __future__ import annotations

import asyncio
import hashlib
import json
import sqlite3
from typing import TYPE_CHECKING, Any
from uuid import UUID, uuid5

from . import _app_lifecycle

if TYPE_CHECKING:
    from .worker import Worker

OPERATIONS = ("usage.snooze", "usage.wake", "usage.resume", "usage.schedule", "usage.cancel")
PROMPT = "Continue where you left off."


def _target(failure: dict) -> str:
    # Rerendering a new reset window or cancelling and rearming must invalidate an old selection.
    fields = ("provider", "account", "nativeThread", "runId", "resetsAt", "requestId")
    selection = json.dumps([failure.get(k) for k in fields]).encode()
    return "usage-limit/" + hashlib.sha256(selection).hexdigest()


def _receives(worker: Worker, attempt: str = "") -> bool:
    return (
        not worker.retiring and not worker.closed.is_set() and worker.provider.connected
        and not worker.provider.busy() and not worker.provider.input_blocked()
        and not worker.terminal.pending_interactions and not worker.steering
        and (worker.turn is None or bool(attempt) and worker.turn is asyncio.current_task())
    )


def _can_start(worker: Worker, target: str, attempt: str = "") -> bool:
    return (
        not worker.inputs.queued()
        and {"send", "queue"}.issubset(worker.qualified_operations)
        and not any(
            key != attempt and row.get("limit_target") == target
            and row["state"] in ("claimed", "unknown", "applied")
            for key, row in worker.inputs.entries.items()
        )
    )


def controls(
    worker: Worker, lifecycle: dict[str, Any], *, attempt: str = ""
) -> tuple[dict[str, str], list[dict[str, Any]]]:
    failure = lifecycle.get("usageLimit")
    if (
        not failure or failure["runId"] != lifecycle.get("latestRunId")
        or failure["nativeThread"] != worker.provider.thread_id
        or failure["provider"] != worker.conversation.scope["provider"]
        or failure["account"] != worker.conversation.scope["account"]
    ):
        return {}, []
    target = _target(failure)
    reset = failure.get("resetsAt")
    label = "Usage limit reached · " if failure["reason"] == "quota_exhausted" else "Rate limit reached · "
    label += "retry at " + reset[:19].replace("T", " ") + " UTC" if reset else "reset time unavailable · retry from the composer"
    armed = failure.get("recoveryState") == "armed"
    claimed = failure.get("recoveryState") == "claimed"
    if armed:
        label += " · resume scheduled"
    elif claimed:
        label += " · retry claimed; check its turn before retrying"
    row = {"id": target, "kind": "usage_limit", "state": "failed", "label": label}
    if not reset or lifecycle["state"] not in ("active", "snoozed") or not _receives(worker, attempt):
        return row, []
    offers = []
    def offer(operation: str, caption: str) -> None:
        offers.append({"operation": operation, "label": caption, "target": target, "forms": [{}]})

    upcoming = reset > lifecycle["observedAt"]
    if upcoming:
        if failure.get("snoozed") is True and lifecycle.get("snoozedUntil") == reset:
            offer("usage.wake", "Show chat now")
        else:
            offer("usage.snooze", "Hide chat until reset")
    if armed:
        offer("usage.cancel", "Cancel scheduled resume")
    elif not claimed and _can_start(worker, target, attempt):
        if upcoming:
            if not worker.session_background_work():
                offer("usage.schedule", "Resume at reset")
        else:
            offer("usage.resume", "Resume now")
    return row, offers


def due(db: sqlite3.Connection, owner: dict) -> dict[str, str] | None:
    """The maintenance scan nominates. The current writer repeats this check inside its claim."""
    life = _app_lifecycle.status(db, owner)
    f = life.get("usageLimit") or {}
    reset = f.get("resetsAt")
    now = life["observedAt"]
    if (
        f.get("recoveryState") != "armed" or not reset or not (f["stoppedAt"] < reset <= now)
        or life["state"] != "active" or life.get("snoozedUntil", "") > now
    ):
        return None
    state = _app_lifecycle._state(db)
    if state.get("phase") != "failed" or state.get("pendingInteraction") or state.get("triageWork"):
        return None
    return {"requestId": f["requestId"], "runId": f["runId"], "resetAt": reset}


def change(failure: dict, operation: str, ident: str) -> None:
    if operation == "usage.cancel":
        failure["recoveryState"] = "cancelled"
    else:
        failure.update(requestId=ident, retryId=str(uuid5(UUID(ident), "usage-limit-resume")), recoveryState="armed")


def _start(worker: Worker, action: str, entry: dict, target: str) -> asyncio.Event:
    entry.update(operation="usage.resume", authored_text=PROMPT, limit_target=target)
    worker.inputs.save()
    event = worker.review_changed[action] = asyncio.Event()
    worker.turn = asyncio.create_task(worker._turn(PROMPT, action))
    return event


async def dispatch_due(worker: Worker, ident: str) -> dict:
    history = worker.conversation.history
    if history is None or not _receives(worker) or worker.session_background_work() or worker.inputs.draft_occupied():
        return {"state": "held"}
    db = history.db
    with db:
        db.execute("BEGIN IMMEDIATE")
        candidate = due(db, worker.conversation.row)
        if not candidate or candidate["requestId"] != ident:
            return {"state": "changed"}
        state = _app_lifecycle._state(db)
        failure = state["usageLimit"]
        retry, target = failure["retryId"], _target(failure)
        if not _can_start(worker, target, retry):
            return {"state": "held"}
        request = {"op": "review-action", "thread": worker.conversation.public, "action_id": retry,
                   "operation": "usage.resume", "target_id": target, "arguments": {}}
        entry, fresh = worker.inputs.reserve(request)
        if not fresh and entry.get("state") != "claimed":
            return {"state": "changed"}
        entry["scheduled_limit"] = ident
        worker.inputs.save()
        # After this commit a lost native response cannot cause a second send, even on a new writer.
        failure["recoveryState"] = "claimed"
        _app_lifecycle._save(db, state)
    event = _start(worker, retry, entry, target)
    try:
        async with asyncio.timeout(8):
            await event.wait()
    except TimeoutError:
        pass
    finally:
        worker.review_changed.pop(retry, None)
    return {"state": entry["state"], "id": ident, "action_id": retry}


def still_claimed(worker: Worker, action: str, entry: dict) -> bool:
    history = worker.conversation.history
    if not history or not _receives(worker, action) or worker.inputs.draft_occupied() or worker.session_background_work():
        return False
    life = _app_lifecycle.status(history.db, worker.conversation.row)
    f = life.get("usageLimit") or {}
    return bool(
        f.get("requestId") == entry["scheduled_limit"] and f.get("retryId") == action
        and f.get("recoveryState") == "claimed" and f.get("nativeThread") == worker.provider.thread_id
        and _target(f) == entry["limit_target"] and life["state"] == "active"
        and life.get("snoozedUntil", "") <= life["observedAt"] and _can_start(worker, _target(f), action)
    )


async def apply(worker: Worker, request: dict[str, Any], entry: dict[str, Any]) -> None:
    action, operation, target = request["action_id"], request["operation"], request.get("target_id", "")
    history = worker.conversation.history
    lifecycle = _app_lifecycle.status(history.db, worker.conversation.row) if history else {}
    _, offers = controls(worker, lifecycle)
    if not history or request.get("arguments") or not any(
        offer["operation"] == operation and offer["target"] == target for offer in offers
    ):
        worker.inputs.settle(action, "refused", reason="usage_limit_changed")
    elif operation == "usage.resume":
        event = _start(worker, action, entry, target)
        try:
            async with asyncio.timeout(15):
                await event.wait()
        except TimeoutError:
            pass
        finally:
            worker.review_changed.pop(action, None)
    else:
        failure = lifecycle["usageLimit"]
        command = {"operation": operation, "expectedLatestRunId": failure["runId"]}
        if operation in ("usage.schedule", "usage.cancel"):
            command["limitTarget"] = target
        elif operation == "usage.snooze":
            command.update(operation="snooze", until=failure["resetsAt"])
        else:
            command["operation"] = "unsnooze"
        entry["limit_change"] = command
        worker.inputs.save()
        done = _app_lifecycle.change(history.db, worker.conversation.row, action, command, worker)
        if done["state"] == "applied":
            entry["native_id"] = failure["runId"]
        worker.inputs.settle(action, done["state"], reason=done.get("reason", ""))
