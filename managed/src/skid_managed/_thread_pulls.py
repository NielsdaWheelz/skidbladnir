"""The pull requests explicitly linked to one app conversation."""

import json
from contextlib import closing
from datetime import datetime
from pathlib import Path
from typing import Any
from uuid import UUID

from ._app_history import _path, open_history
from ._app_lifecycle import _save, _state


def thread_pulls(results: Path, owner: dict[str, Any], request: dict[str, Any]) -> dict[str, Any]:
    expected = owner["environment"], owner["thread"]
    path = _path(results, owner["thread"])
    if not path.is_file():
        raise ValueError("app conversation is unavailable")
    ident, operation = request.get("id"), request.get("operation")
    apply_link = operation == "link" and "snapshot" in request
    refresh = request.get("refresh", [])
    write = bool(refresh or apply_link or operation == "unlink")
    with closing(open_history(path, expected if write else None)) as db, db:
        if write:
            db.execute("BEGIN IMMEDIATE")
        if db.execute("SELECT environment,thread FROM app").fetchall() != [expected]:
            raise ValueError("different app conversation")
        state = _state(db)
        if state.get("deletedAt"):
            raise ValueError("conversation was deleted")
        linked = state.get("pullRequests", {})
        if ident:
            if str(UUID(ident)) != ident or operation not in ("link", "unlink"):
                raise ValueError("invalid pull request action")
            reference = request["reference"]
            command = json.dumps(["pullRequests", operation, reference], separators=(",", ":"))
            prior = db.execute(
                "SELECT request FROM lifecycle_receipts WHERE id=?", (ident,)
            ).fetchone()
            if prior:
                return {
                    "linked": list(linked.values()),
                    "recorded": prior[0] == command,
                    "conflict": prior[0] != command,
                }
            if not write:
                return {"linked": list(linked.values())}
            if apply_link:
                snapshot = request["snapshot"]
                linked[snapshot["url"].lower()] = snapshot
            else:
                linked.pop(reference.lower(), None)
            db.execute(
                "INSERT INTO lifecycle_receipts(id,request,result) VALUES (?,?,?)",
                (ident, command, "{}"),
            )
        changed = bool(ident)
        for snapshot in refresh:
            key = snapshot["url"].lower()
            prior = linked.get(key)
            if (
                prior is not None
                and prior != snapshot
                and datetime.fromisoformat(snapshot["updatedAt"])
                >= datetime.fromisoformat(prior["updatedAt"])
            ):
                linked[key] = snapshot
                changed = True
        if changed:
            if linked:
                state["pullRequests"] = linked
            else:
                state.pop("pullRequests", None)
            _save(db, state)
        return {"linked": list(linked.values()), "recorded": bool(ident)}
