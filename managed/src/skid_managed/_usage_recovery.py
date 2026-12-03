"""Explicit recovery of one terminal provider usage failure. An undated failure uses the composer."""

from __future__ import annotations

import asyncio
from typing import TYPE_CHECKING, Any

from . import _app_lifecycle

if TYPE_CHECKING:
    from .worker import Worker

OPERATIONS = ("usage.snooze", "usage.wake", "usage.resume")


def controls(
    worker: Worker, lifecycle: dict[str, Any], *, attempt: str = ""
) -> tuple[dict[str, str], list[dict[str, Any]]]:
    failure = lifecycle.get("usageLimit")
    if (
        not failure
        or failure["runId"] != lifecycle.get("latestRunId")
        or failure["nativeThread"] != worker.provider.thread_id
        or failure["provider"] != worker.conversation.scope["provider"]
        or failure["account"] != worker.conversation.scope["account"]
    ):
        return {}, []
    target = "usage-limit/" + failure["runId"]
    reset = failure.get("resetsAt")
    label = (
        "Usage limit reached · "
        if failure["reason"] == "quota_exhausted"
        else "Rate limit reached · "
    )
    label += (
        "retry at " + reset[:19].replace("T", " ") + " UTC"
        if reset
        else "reset time unavailable · retry from the composer"
    )
    row = {"id": target, "kind": "usage_limit", "state": "failed", "label": label}
    if (
        not reset
        or lifecycle["state"] == "settled"
        or worker.retiring
        or worker.closed.is_set()
        or not worker.provider.connected
        or worker.provider.busy()
        or worker.provider.input_blocked()
        or worker.terminal.pending_interactions
        or worker.steering
        or worker.turn is not None
        and not (attempt and worker.turn is asyncio.current_task())
    ):
        return row, []
    if reset > lifecycle["observedAt"]:
        wake = failure.get("snoozed") is True and lifecycle.get("snoozedUntil") == reset
        operation, caption = (
            ("usage.wake", "Show chat now") if wake else ("usage.snooze", "Hide chat until reset")
        )
    elif (
        worker.inputs.queued()
        or not {"send", "queue"}.issubset(worker.qualified_operations)
        or any(
            key != attempt
            and row.get("limit_target") == target
            and row["state"] in ("claimed", "unknown", "applied")
            for key, row in worker.inputs.entries.items()
        )
    ):
        return row, []
    else:
        operation, caption = "usage.resume", "Resume now"
    return row, [{"operation": operation, "label": caption, "target": target, "forms": [{}]}]


async def apply(worker: Worker, request: dict[str, Any], entry: dict[str, Any]) -> None:
    action, operation, target = (
        request["action_id"],
        request["operation"],
        request.get("target_id", ""),
    )
    history = worker.conversation.history
    lifecycle = _app_lifecycle.status(history.db, worker.conversation.row) if history else {}
    _, offers = controls(worker, lifecycle)
    if (
        not history
        or request.get("arguments")
        or not any(
            offer["operation"] == operation and offer["target"] == target for offer in offers
        )
    ):
        worker.inputs.settle(action, "refused", reason="usage_limit_changed")
    elif operation == "usage.resume":
        prompt = "Continue where you left off."
        entry.update(operation=operation, authored_text=prompt, limit_target=target)
        worker.inputs.save()
        event = worker.review_changed[action] = asyncio.Event()
        worker.turn = asyncio.create_task(worker._turn(prompt, action))
        try:
            async with asyncio.timeout(15):
                await event.wait()
        except TimeoutError:
            pass
        finally:
            worker.review_changed.pop(action)
    else:
        failure = lifecycle["usageLimit"]
        command = {
            "operation": "unsnooze" if operation == "usage.wake" else "snooze",
            "expectedLatestRunId": failure["runId"],
        }
        if operation == "usage.snooze":
            command["until"] = failure["resetsAt"]
        entry["limit_change"] = command
        worker.inputs.save()
        done = _app_lifecycle.change(history.db, worker.conversation.row, action, command, worker)
        if done["state"] == "applied":
            entry["native_id"] = failure["runId"]
        worker.inputs.settle(action, done["state"], reason=done.get("reason", ""))
