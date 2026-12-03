"""Order a goal clear with the conversation's existing queue and native turn."""

from __future__ import annotations

import asyncio
from typing import TYPE_CHECKING, Any

from .errors import AgentRuntimeError, UnsupportedCapability

if TYPE_CHECKING:
    from .worker import Worker


def actions(worker: Worker) -> list[dict[str, Any]]:
    rows = worker.provider.available_actions()
    goal = next((row for row in rows if row["operation"] == "goal.clear" and "_goal" in row), None)
    if goal is None:
        return rows
    if not (worker.turn or worker.steering or worker.provider.busy() or worker.inputs.queued()):
        return [row for row in rows if row is not goal] if goal["_goal"] == ["", ""] else rows
    goal["label"] = "Clear goal after queued work"
    goal["scope"] = "the current turn and older queued messages finish first"
    goal["_queued_goal"] = True
    if not worker.provider.permits("queue"):
        goal["reason"] = "queue unavailable for this session"
        return rows
    root = worker.provider.root_id
    if not root or not goal["_goal_active"] or worker.provider.input_blocked() or worker.steering:
        return rows
    if worker._unbound_queue() or any(
        item.get("goal_stop_root") == root
        or (
            item.get("native_maintenance")
            and (
                item.get("actual_root") == root
                or item["state"] == "claimed"
                and not item.get("accepted_item")
            )
        )
        for item in worker.inputs.entries.values()
    ):
        return rows
    stop = (
        ("session.interrupt", worker.provider.thread_id)
        if worker.provider.attachment_provider == "Claude"
        else ("work.stop", root)
    )
    if any(
        (r["operation"], r.get("target")) == stop and not r.get("reason") for r in rows
    ) and worker.provider.permits(stop[0]):
        rows.append(
            {
                **goal,
                "target": root,
                "label": "Stop this turn and clear goal",
                "scope": (
                    "interrupt the current Claude turn, then clear this goal · other messages stay in order"
                    if stop[0] == "session.interrupt"
                    else "stop the selected turn, then clear this goal · other messages stay in order"
                ),
                "_stop": stop[0],
                "_goal_target": goal["target"],
            }
        )
    return rows


async def enqueue(worker: Worker, request: dict[str, Any], offer: dict[str, Any]) -> None:
    action = request["action_id"]
    if request.get("arguments"):
        worker.inputs.settle(action, "invalid", reason="invalid_arguments")
        return
    entry = worker.inputs.entries[action]
    entry.update(goal_clear=offer["_goal"], goal_target=offer.get("_goal_target", offer["target"]))
    stop = offer.get("_stop")
    if stop:
        entry["goal_stop_root"] = offer["target"]
        entry["stopping_goal_turn"] = True
    worker.inputs.admit_queue(action, "/goal clear", first=bool(stop))
    worker.terminal.changed()
    if not stop:
        worker._wake_queue()
        return
    normal_order = worker.inputs.data["next_queue"]
    try:
        entry["goal_stop_native"] = await worker.provider.stop_goal_turn(
            offer["target"], offer["_goal"]
        )
    except asyncio.CancelledError:
        entry["goal_stop_unconfirmed"] = True
        raise
    except Exception as error:
        if isinstance(error, UnsupportedCapability) or (
            isinstance(error, AgentRuntimeError) and error.code == "turn_ended_before_stop"
        ):
            # The chosen turn ended or became ineligible before its stop.
            entry.pop("goal_stop_root", None)
            entry["queue_order"] = normal_order
            entry["goal_stop_skipped"] = True
        else:
            entry["goal_stop_unconfirmed"] = True
    finally:
        entry.pop("stopping_goal_turn", None)
        worker.inputs.save()
        worker._wake_queue()


async def apply(worker: Worker, action: str, entry: dict[str, Any]) -> None:
    if entry["thread"] != worker.conversation.public:
        worker._record(action, "refused", reason="target_changed")
        return
    if (
        worker.retiring
        or not worker.provider.permits("goal.clear")
        or not any(
            row["operation"] == "goal.clear"
            and row.get("target") == entry["goal_target"]
            and row.get("_goal") == entry["goal_clear"]
            and not row.get("reason")
            for row in worker.provider.available_actions()
        )
    ):
        worker._record(action, "refused", reason="goal_changed")
        return
    # A crash after this claim must never repeat an operation of uncertain effect.
    worker.inputs.settle(action, "claimed")
    try:
        native = await worker.provider.clear_selected_goal(action, entry["goal_clear"])
    except UnsupportedCapability as error:
        worker._record(action, "refused", reason=error.reason)
    except asyncio.CancelledError:
        worker._record(action, "unknown", reason="outcome_unconfirmed")
        raise
    except Exception:
        worker._record(action, "unknown", reason="outcome_unconfirmed")
    else:
        entry["native_id"] = native
        worker._record(
            action, "applied", reason="no_goal_set" if entry["goal_clear"] == ["", ""] else ""
        )


async def observe(worker: Worker, action: str, entry: dict[str, Any]) -> None:
    native = await worker.provider.goal_clear_receipt(action, entry["goal_clear"])
    if native:
        entry["native_id"] = native
        worker._record(
            action, "applied", reason="no_goal_set" if entry["goal_clear"] == ["", ""] else ""
        )
