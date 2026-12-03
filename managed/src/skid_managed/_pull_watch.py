"""One app history owns each watch cursor and the exact queued notice for its observation."""

import json
import sqlite3
from collections.abc import Callable
from contextlib import closing
from pathlib import Path
from typing import Any

from ._app_history import _path, open_history
from ._app_lifecycle import _parent_archive, _save, _state, mark_sent
from ._thread_pulls import observe_snapshot


def holding(state: dict[str, Any]) -> bool:
    return any(
        watch.get("until") == "merged" or watch.get("checksPending", True)
        for link in state.get("pullRequests", {}).values()
        if (watch := link.get("watch"))
    )


def admit(db: sqlite3.Connection, ident: str, epoch: str, text: str, enqueue: Callable[[], None]) -> bool:
    """Serialize the first queue admission with manual settlement. Replays use the input receipt."""
    with db:
        db.execute("BEGIN IMMEDIATE")
        state = _state(db)
        pending = state.get("pullWatchPending", {}).get(ident)
        if (not pending or pending.get("text") != text or pending.get("delivery", {}).get("epoch") != epoch
                or any(state.get(k) for k in ("settledAt", "archivedAt", "deletedAt"))):
            return False
        enqueue()
        mark_sent(state, scheduled=True)
        _save(db, state)
        return True


def targets(state: dict[str, Any]) -> list[dict]:
    return [
        {"url": link["url"], "generation": link["watchId"], "before": link["watch"]}
        for link in state.get("pullRequests", {}).values()
        if link.get("watch")
    ]


def watches(results: Path, environment: str, after: str) -> dict:
    from ._conversations import _records, _uuid

    threads = sorted(t for path in results.glob("conversation-*.sqlite3")
                     if _uuid(t := path.stem.removeprefix("conversation-")) and t > after)
    selected: dict[str, dict] = {}
    for thread in threads[:64]:
        try:
            with closing(open_history(_path(results, thread))) as db:
                if db.execute("SELECT environment,thread FROM app").fetchall() != [(environment, thread)]:
                    continue
                state = _state(db)
                links, pending = targets(state), list(state.get("pullWatchPending", {}).values())
                if (links or pending) and not state.get("deletedAt"):
                    selected[thread] = {"thread": thread, "links": links, "pending": pending,
                                        "settled": bool(state.get("settledAt") or state.get("archivedAt") or (results / f"delegation-{thread}.json").is_file())}
        except (OSError, ValueError, TypeError, KeyError, sqlite3.Error):
            continue
    if selected:
        for owner in sorted(_records(results, environment, threads=set(selected), maintenance=True),
                            key=lambda row: row["updated"]):
            item = selected[owner["thread"]]
            if not owner.get("closedReason"):
                item["cwd"] = owner["cwd"]
    return {"candidates": [row for row in selected.values() if row.get("cwd")],
            "next": threads[63] if len(threads) > 64 else ""}


def update(results: Path, owner: dict, cmd: dict) -> dict:
    identity = owner["environment"], owner["thread"]
    path = _path(results, owner["thread"])
    if not path.is_file():
        raise ValueError("app conversation does not exist")
    with closing(open_history(path, identity)) as db, db:
        db.execute("BEGIN IMMEDIATE")
        if db.execute("SELECT environment,thread FROM app").fetchall() != [identity]:
            raise ValueError("pull request watch owner changed")
        state = _state(db)
        if state.get("deletedAt") or _parent_archive(db, owner, state) == "deleted":
            raise ValueError("app conversation deleted")
        links = state.get("pullRequests", {})
        pending = state.get("pullWatchPending", {})
        ident = cmd.get("id", "")
        if cmd["operation"] in ("prepare", "bind", "finish"):
            value = pending.get(ident)
            if value is None:
                return {"pending": []}
            operation = cmd["operation"]
            stopped = bool(state.get("settledAt") or state.get("archivedAt") or _parent_archive(db, owner, state))
            if operation != "finish" and value.get("delivery") != cmd.get("previous"):
                raise ValueError("the pending watch delivery changed")
            if operation == "finish" or stopped:
                saved = db.execute("SELECT result FROM lifecycle_receipts WHERE request='pullWatchEvent' AND id=?", (ident,)).fetchone()
                if not saved:
                    raise ValueError("pull request watch event is unavailable")
                record = json.loads(saved[0])
                outcome = {"delivery": cmd["receipt"]} if operation == "finish" else {"noticeState": "not_sent"}
                for source in record["sources"]:
                    source["event"].update(outcome)
                db.execute("UPDATE lifecycle_receipts SET result=? WHERE id=? AND request='pullWatchEvent'", (json.dumps(record), ident))
                for link in links.values():
                    if (event := link.get("lastEvent")) and event.get("id") == ident:
                        event.update(outcome)
                del pending[ident]
            elif operation == "prepare":
                return {"pending": [value]}
            else:
                value["delivery"] = cmd["delivery"]
        else:
            updates = cmd["updates"]
            # A concurrent stop, re-watch or independent sweep wins. Discard the
            # whole combined notice; a later pass observes each surviving watch.
            if any(
                (link := links.get(u["url"].lower())) is None
                or link.get("watchId") != u["generation"]
                or link.get("watch") != u["before"]
                for u in updates
            ):
                return {"pending": []}
            quiet = bool(state.get("settledAt") or state.get("archivedAt") or _parent_archive(db, owner, state))
            sources = []
            for u in updates:
                link = links[u["url"].lower()]
                if snapshot := u.get("snapshot"):
                    observe_snapshot(link, snapshot)
                if quiet or u.get("ended"):
                    link["endedWatch"] = u["next"]
                    link.pop("watch", None)
                    link.pop("watchId", None)
                else:
                    link["watch"] = u["next"]
                if u.get("kinds") and not quiet:
                    event = {"id": ident, "at": cmd["at"], "kinds": u["kinds"], "remarks": u.get("remarks") or []}
                    link["lastEvent"] = event
                    summaries = link.setdefault("events", [])
                    summaries.insert(0, {k: event[k] for k in ("id", "at", "kinds")})
                    del summaries[20:]
                    sources.append({"url": link["url"], "number": link["number"], "snapshot": link.get("snapshot"), "event": event})
            if ident and not quiet:
                db.execute("INSERT INTO lifecycle_receipts VALUES (?,?,?)", (ident, "pullWatchEvent", json.dumps({"sources":sources})))
                pending.setdefault(ident, {"id": ident, "text": cmd["text"]})
        if pending:
            state["pullWatchPending"] = pending
        else:
            state.pop("pullWatchPending", None)
        _save(db, state)
        return {"pending": list(pending.values())}
