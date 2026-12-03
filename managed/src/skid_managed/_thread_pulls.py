"""The pull requests explicitly linked to one app conversation."""

from contextlib import closing
import json
from pathlib import Path
from typing import Any
from uuid import UUID

from ._app_history import _path, open_history
from ._app_lifecycle import _save, _state


def thread_pulls(results: Path, owner: dict[str, Any], request: dict[str, Any]) -> dict[str, Any]:
    expected = owner["environment"], owner["thread"]
    with closing(open_history(_path(results, owner["thread"]), expected)) as db, db:
        ident = request.get("id")
        if ident:
            if str(UUID(ident)) != ident:
                raise ValueError("invalid pull request action")
            db.execute("BEGIN IMMEDIATE")
        if db.execute("SELECT environment,thread FROM app").fetchall() != [expected]:
            raise ValueError("different app conversation")
        state = _state(db)
        if state.get("deletedAt"):
            raise ValueError("conversation was deleted")
        linked = state.get("pullRequests", {})
        if ident:
            operation, url = request["operation"], request["url"]
            key = url.lower()
            command = json.dumps(["pullRequests", operation, key], separators=(",", ":"))
            prior = db.execute("SELECT request FROM lifecycle_receipts WHERE id=?", (ident,)).fetchone()
            if prior and prior[0] != command:
                raise ValueError("pull request action changed")
            if prior is None:
                if operation == "link":
                    snapshot = request["snapshot"]
                    if snapshot["url"].lower() != key:
                        raise ValueError("pull request changed")
                    linked[key] = snapshot
                elif operation == "unlink":
                    linked.pop(key, None)
                else:
                    raise ValueError("unknown pull request action")
                if linked:
                    state["pullRequests"] = linked
                else:
                    state.pop("pullRequests", None)
                _save(db, state)
                db.execute("INSERT INTO lifecycle_receipts VALUES (?,?,?)", (ident, command, "{}"))
        return {"linked": list(linked.values())}
