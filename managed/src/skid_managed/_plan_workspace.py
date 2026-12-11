"""Save one retained proposed plan in the workspace of its current writer."""

from __future__ import annotations

import errno
import sqlite3
from typing import TYPE_CHECKING, Any

from ._proposed_plan import export_plan
from ._workspace_write import replace, valid_path, workspace

if TYPE_CHECKING:
    from .worker import Worker

OPERATION = "plan.save"


def save(worker: Worker, request: dict[str, Any], entry: dict[str, Any]) -> None:
    action = request["action_id"]
    args = request.get("arguments", {})
    detail, path = args.get("detail"), args.get("path")
    if (
        request.get("target_id")
        or args.keys() != {"detail", "path"}
        or not isinstance(detail, dict)
        or detail.keys() != {"sourceThreadId", "sourceItemId", "revision"}
        or not all(isinstance(value, str) and value for value in detail.values())
        or not valid_path(path)
    ):
        worker.inputs.settle(action, "invalid", reason="invalid_arguments")
        return
    root = workspace(worker)
    if root is None or worker.view.history is None:
        worker.inputs.settle(action, "refused", reason="workspace_unavailable")
        return
    try:
        block = worker.view.history.item_detail(detail, require_current=True)
        if block is None:
            raise ValueError("missing plan")
        _, markdown = export_plan(block, detail)
    except (ValueError, sqlite3.Error):
        worker.inputs.settle(action, "refused", reason="selected_plan_unavailable")
        return
    try:
        durable = replace(root, path, markdown.encode()) is not None
    except ValueError:
        worker.inputs.settle(action, "invalid", reason="invalid_workspace_path")
    except OSError as error:
        worker.inputs.settle(
            action,
            "failed",
            reason=(
                "workspace_path_unavailable"
                if error.errno in (errno.EACCES, errno.ELOOP, errno.ENOTDIR)
                else "workspace_write_failed"
            ),
        )
    else:
        if durable:
            entry["native_id"] = path
            worker.inputs.settle(action, "applied")
        else:
            worker.inputs.settle(action, "unknown", reason="workspace_save_unconfirmed")
