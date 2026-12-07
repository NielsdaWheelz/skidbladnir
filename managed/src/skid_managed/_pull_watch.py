"""One app history owns each watch cursor and the exact queued notice for its observation."""

import json
import sqlite3
import sys
from collections.abc import Callable
from contextlib import closing
from pathlib import Path
from typing import Any

from ._app_history import _path, open_history
from ._app_lifecycle import _save, _state, mark_sent, parent_archive
from ._thread_pulls import observe_snapshot


def watch_catalog(args: list[str]) -> None:
    from ._conversations import catalog

    if len(args) != 2:
        raise SystemExit("expected a results directory and environment")
    data = bytearray()
    while page := sys.stdin.buffer.readline(65_537):
        if len(page) > 65_536 or not page.endswith(b"\n"):
            raise SystemExit("incomplete pull watch request")
        data.extend(page[:-1])
    query = json.loads(data)
    if query.keys() != {"environment", "pullWatch"}:
        raise SystemExit("expected a pull watch request")
    value = catalog(Path(args[0]), args[1], query)
    reply = json.dumps(value, ensure_ascii=False, separators=(",", ":")).encode()
    width = 256 * 1024 - 1
    for pos in range(0, len(reply), width):
        sys.stdout.buffer.write(reply[pos:pos + width] + b"\n")


def holding(state: dict[str, Any]) -> bool:
    return any(
        watch.get("until") == "merged" or watch.get("checksPending", True)
        for link in state.get("pullRequests", {}).values()
        if (watch := link.get("watch"))
    )


def stopped(results: Path, owner: dict, state: dict) -> bool:
    return bool(
        state.get("settledAt") or state.get("archivedAt") or state.get("deletedAt")
        or (results / f"delegation-{owner['thread']}.json").is_file()
        or parent_archive(results, owner, state)
    )


def admit(db: sqlite3.Connection, results: Path, owner: dict, ident: str, epoch: str,
          text: str, enqueue: Callable[[], None]) -> bool:
    """Serialize the first queue admission with manual settlement. Replays use the input receipt."""
    with db:
        db.execute("BEGIN IMMEDIATE")
        state = _state(db)
        pending = state.get("pullWatchPending", {}).get(ident)
        if (not pending or pending.get("text") != text or pending.get("delivery", {}).get("epoch") != epoch
                or stopped(results, owner, state)):
            return False
        mark_sent(state, scheduled=True)
        _save(db, state)
        enqueue()
        return True


def targets(db: sqlite3.Connection, state: dict[str, Any]) -> list[dict]:
    links = {
        link["url"].lower(): {"url": link["url"], "generation": link["watchId"], "before": link["watch"],
                              "lastEvent": link.get("lastEvent", {}).get("id", ""), "versions": {}}
        for link in state.get("pullRequests", {}).values() if link.get("watch")
    }
    legacy = {url: target["generation"] for url, target in links.items()
              if "remarkVersions" not in target["before"]}
    if legacy:
        # A pre-upgrade watch has no complete remark baseline. Its watch command
        # and subsequent observations are ordered receipts in the same database.
        rows = db.execute("""
            SELECT t.key, r.value->>'$.kind', r.value->>'$.id', r.value->>'$.version'
            FROM json_each(?) t JOIN lifecycle_receipts start ON start.id=t.value
            JOIN lifecycle_receipts e ON e.rowid>start.rowid AND e.request='pullWatchEvent',
                 json_each(e.result,'$.sources') s, json_each(s.value,'$.event.remarks') r
            WHERE lower(s.value->>'$.url')=t.key
            ORDER BY e.rowid, r.key
        """, (json.dumps(legacy),))
        for url, kind, ident, version in rows:
            links[url]["versions"][kind + ":" + ident] = version or ""
    return list(links.values())


def watches(results: Path, environment: str, after: str) -> dict:
    from ._conversations import _records, _uuid

    threads = sorted(t for path in results.glob("conversation-*.sqlite3")
                     if _uuid(t := path.stem.removeprefix("conversation-")) and t > after)
    selected: dict[str, tuple[dict, dict]] = {}
    for thread in threads[:64]:
        try:
            with closing(open_history(_path(results, thread))) as db:
                if db.execute("SELECT environment,thread FROM app").fetchall() != [(environment, thread)]:
                    continue
                db.execute("BEGIN")
                state = _state(db)
                links, pending = targets(db, state), list(state.get("pullWatchPending", {}).values())
                if (links or pending) and not state.get("deletedAt"):
                    selected[thread] = (state, {"thread": thread, "links": links, "pending": pending})
        except (OSError, ValueError, TypeError, KeyError, sqlite3.Error):
            continue
    if selected:
        for owner in sorted(_records(results, environment, threads=set(selected), maintenance=True),
                            key=lambda row: row["updated"]):
            state, item = selected[owner["thread"]]
            if not owner.get("closedReason"):
                item["cwd"] = owner["cwd"]
                item["settled"] = stopped(results, owner, state)
    return {"candidates": [row for _, row in selected.values() if row.get("cwd")],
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
        if state.get("deletedAt") or parent_archive(results, owner, state) == "deleted":
            raise ValueError("app conversation deleted")
        links = state.get("pullRequests", {})
        pending = state.get("pullWatchPending", {})
        ident = cmd.get("id", "")
        if cmd["operation"] in ("prepare", "bind", "finish"):
            value = pending.get(ident)
            if value is None:
                return {"pending": []}
            operation = cmd["operation"]
            prior_target = (cmd.get("previous") or {}).get("target")
            receiver_changed = prior_target and (
                owner["account"] != prior_target["account"] or owner["profile"] != prior_target["profile"]
                or owner["provider"].lower() != prior_target["foreground"]["provider"].lower()
            )
            if operation != "finish" and value.get("delivery") != cmd.get("previous"):
                raise ValueError("the pending watch delivery changed")
            if operation == "finish" or receiver_changed or stopped(results, owner, state):
                saved = db.execute("SELECT result FROM lifecycle_receipts WHERE request='pullWatchEvent' AND id=?", (ident,)).fetchone()
                if not saved:
                    raise ValueError("pull request watch event is unavailable")
                record = json.loads(saved[0])
                outcome = {"delivery": cmd["receipt"]} if operation == "finish" else {"noticeState": "not_sent"}
                for source in record["sources"]:
                    if any(kind != "remarks" for kind in source["event"]["kinds"]):
                        source["event"].update(outcome)
                db.execute("UPDATE lifecycle_receipts SET result=? WHERE id=? AND request='pullWatchEvent'", (json.dumps(record), ident))
                for link in links.values():
                    if (event := link.get("lastEvent")) and event.get("id") == ident and any(k != "remarks" for k in event["kinds"]):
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
                or link.get("lastEvent", {}).get("id", "") != u.get("lastEvent", "")
                for u in updates
            ):
                return {"pending": []}
            quiet = stopped(results, owner, state)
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
                    link["lastEvent"] = {k: event[k] for k in ("id", "at", "kinds")}
                    summaries = link.setdefault("events", [])
                    summaries.insert(0, {k: event[k] for k in ("id", "at", "kinds")})
                    del summaries[20:]
                    sources.append({"url": link["url"], "number": link["number"], "snapshot": link.get("snapshot"), "event": event})
            if ident and not quiet:
                db.execute("INSERT INTO lifecycle_receipts VALUES (?,?,?)", (ident, "pullWatchEvent", json.dumps({"sources":sources})))
                if cmd.get("text"):
                    pending.setdefault(ident, {"id": ident, "text": cmd["text"]})
        if pending:
            state["pullWatchPending"] = pending
        else:
            state.pop("pullWatchPending", None)
        _save(db, state)
        return {"pending": list(pending.values())}
