"""Explicit pull request links and watches in one saved app conversation."""

import hashlib
import json
import sqlite3
import unicodedata
from contextlib import closing
from datetime import UTC, datetime
from pathlib import Path
from typing import Any
from uuid import UUID

from ._app_history import _path, open_history
from ._app_lifecycle import _save, _state


def valid_remark(url: str, row: Any) -> bool:
    if not isinstance(row, dict) or not {"at", "id", "kind", "author", "url", "excerpt"} <= row.keys():
        return False
    if row.keys() - {"version", "body", "sha256", "at", "id", "kind", "author", "url", "excerpt", "path", "clipped", "reviewState"}:
        return False
    if not all(isinstance(s, str) and len(s) <= 2048 and not any(unicodedata.category(c) == "Cc" for c in s)
               for k, s in row.items() if k not in ("clipped", "body")):
        return False
    try:
        aware = datetime.fromisoformat(row["at"]).tzinfo is not None
    except ValueError:
        return False
    body = row.get("body", "")
    if not isinstance(body, str) or "\0" in body:
        return False
    try:
        digest = hashlib.sha256(body.encode()).hexdigest()
        fields = [row.get(k, "") for k in ("kind", "id", "author", "at", "url", "path", "reviewState")]
        version = hashlib.sha256("\0".join([*fields, digest]).encode()).hexdigest()
    except UnicodeEncodeError:
        return False
    return bool(row.get("sha256") == digest and row.get("version") == version and aware and row["id"] and row["author"] and row["kind"] in ("issue-comment", "review", "review-comment")
                and type(row.get("clipped", False)) is bool and len(row["excerpt"]) <= 200
                and (row["url"] == url or row["url"].startswith((url + "#", url + "/"))))


def pull_prompt(pr: dict) -> str:
    def quote(value: str) -> str:
        return json.dumps(value, ensure_ascii=False)

    state = "draft" if pr["state"] == "open" and pr["isDraft"] else pr["state"]
    if at := pr.get("updatedAt"):
        state += " at " + at
    text = (f'pull request #{pr["number"]} (forge data, {state}, title {quote(pr["title"])}, '
            f'branch {quote(pr["headBranch"])} targeting {quote(pr["baseBranch"])}, {pr["url"]})')
    if r := pr.get("remark"):
        text += (f'\nselected {r["kind"]} by {r["author"]} at {r["at"]} ({r["url"]}, sha256 {r["sha256"]})\n'
                 f'{r.get("body", "")}\n[end selected comment {r["sha256"]}]')
    return text


def remark_history(db: sqlite3.Connection, thread: str, request: dict) -> dict:
    url = request.get("query", "").lower()
    event = request.get("event", "")
    scope = hashlib.sha256("\0".join((thread, url, event)).encode()).hexdigest()[:16]
    cursor = request.get("cursor")
    offset = 0
    if cursor:
        try:
            anchor, position, bound = cursor.split(".")
            offset = int(position)
            if bound != scope or offset < 0 or offset >= 2**63 or str(UUID(anchor)) != anchor:
                raise ValueError
        except (ValueError, AttributeError):
            return {"linked": [], "invalidCursor": True}
    else:
        newest = db.execute("SELECT id FROM lifecycle_receipts WHERE request='pullWatchEvent' ORDER BY rowid DESC LIMIT 1").fetchone()
        if not newest:
            return {"linked": [], "sources": []}
        anchor = newest[0]
    ceiling = db.execute("SELECT rowid FROM lifecycle_receipts WHERE id=? AND request='pullWatchEvent'", (anchor,)).fetchone()
    if not ceiling:
        return {"linked": [], "invalidCursor": True}

    # A later observation cannot reorder an open page. Newest committed version
    # wins per PR, kind and forge id, including edits at an equal timestamp.
    rows = db.execute("""
        WITH remarks AS (
          SELECT e.rowid AS sequence, s.key AS source_pos, r.key AS pos,
                 json_remove(s.value, '$.event.remarks') AS source, r.value AS remark,
                 row_number() OVER (
                   PARTITION BY lower(s.value->>'$.url'), r.value->>'$.kind', r.value->>'$.id'
                   ORDER BY e.rowid DESC, r.key DESC
                 ) AS newest
          FROM lifecycle_receipts e, json_each(e.result,'$.sources') s, json_each(s.value,'$.event.remarks') r
          WHERE e.request='pullWatchEvent' AND e.rowid <= ? AND (?='' OR lower(s.value->>'$.url')=?)
                AND (?='' OR e.id=?)
        ) SELECT source,remark FROM remarks WHERE newest=1
          ORDER BY sequence DESC, source_pos, pos LIMIT 11 OFFSET ?
    """, (ceiling[0], url, url, event, event, offset)).fetchall()
    sources: list[dict] = []
    budget = 256 * 1024 - 1024  # private catalog response, including the cursor and framing
    consumed = 0
    for source, remark in rows[:10]:
        size = len(source.encode()) + len(remark.encode()) + 16
        if consumed and size > budget:
            break
        budget -= size
        consumed += 1
        item = json.loads(source)
        # The bookmark can use a different owner/repository case. Give the
        # selector the verified PR spelling that the full read will return.
        if snapshot := item.get("snapshot"):
            if item["url"].lower() == snapshot["url"].lower():
                item["url"] = snapshot["url"]
        if not sources or (sources[-1]["url"], sources[-1]["event"]["id"]) != (item["url"], item["event"]["id"]):
            item["event"]["remarks"] = []
            sources.append(item)
        sources[-1]["event"]["remarks"].append(json.loads(remark))
    result: dict = {"linked": [], "sources": sources}
    if len(rows) > consumed:
        result["nextCursor"] = f"{anchor}.{offset + consumed}.{scope}"
    return result


def link_revision(link: dict | None) -> str:
    if link is None:
        return ""
    watch = link.get("watch")
    state = [link["url"], link.get("watchId"), watch.get("until", "checks") if watch else None]
    return hashlib.sha256(json.dumps(state, separators=(",", ":")).encode()).hexdigest()


def public_links(links: dict) -> list[dict]:
    result: list[dict] = []
    for link in links.values():
        row = {key: link[key] for key in ("number", "url", "snapshot", "lastEvent", "events") if key in link}
        row["revision"] = link_revision(link)
        if watch := link.get("watch"):
            row["watchUntil"] = watch.get("until", "checks")
            if "checksPending" in watch:
                row["checksPending"] = watch["checksPending"]
        result.append(row)
    return result


def observe_snapshot(link: dict, snapshot: dict) -> bool:
    if link["url"].lower() != snapshot["url"].lower() or link["number"] != snapshot["number"]:
        raise ValueError("the observed pull request changed")
    old = link.get("snapshot")
    if (
        old == snapshot
        or old
        and datetime.fromisoformat(snapshot["updatedAt"]) < datetime.fromisoformat(old["updatedAt"])
    ):
        return False
    link["snapshot"] = snapshot
    return True


def change_watch(link: dict, operation: str, until: str, ident: str) -> None:
    if operation == "unwatch":
        if watch := link.pop("watch", None):
            link["endedWatch"] = watch
        link.pop("watchId", None)
        return
    if link.get("snapshot", {}).get("state") in ("merged", "closed"):
        return
    watch = link.get("watch")
    if watch is None:
        stamp = datetime.now(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")
        prior = link.get("endedWatch", {})
        watch = {
            "headSha": None,
            "failedChecks": [],
            "passed": False,
            "passedChecks": [],
            "conflicting": False,
            "awaitingBaseline": "all",
            **prior,
            "startedAt": stamp,
            "remarksThrough": stamp,
            "remarkIds": [],
            "remarkVersions": {},
            "wakes": 0,
        }
        watch.pop("until", None)
        link["watch"] = watch
        link["watchId"] = ident
    if until == "merged":
        watch["until"] = until
    elif until == "checks":
        watch.pop("until", None)


def thread_pulls(results: Path, owner: dict[str, Any], request: dict[str, Any]) -> dict[str, Any]:
    expected = owner["environment"], owner["thread"]
    path = _path(results, owner["thread"])
    if not path.is_file():
        raise ValueError("app conversation is unavailable")
    ident, operation = request.get("id"), request.get("operation")
    url, refresh = request.get("url"), request.get("refresh", [])
    # A missing canonical address means observe this exact receipt first. No
    # provider, forge or project lookup is required for an already saved link.
    batch = operation in ("linkMany", "unlinkStates")
    write = bool(refresh or url or batch)
    outcome: dict = {}
    with closing(open_history(path, expected if write else None)) as db, db:
        if write:
            db.execute("BEGIN IMMEDIATE")
        if db.execute("SELECT environment,thread FROM app").fetchall() != [expected]:
            raise ValueError("different app conversation")
        state = _state(db)
        if state.get("deletedAt"):
            raise ValueError("conversation was deleted")
        links = state.get("pullRequests", {})
        if request.get("history"):
            return remark_history(db, owner["thread"], request)
        if selection := request.get("selection"):
            event = selection["event"]
            prior = db.execute("SELECT result FROM lifecycle_receipts WHERE id=? AND request='pullWatchEvent'", (event,)).fetchone()
            for source in json.loads(prior[0])["sources"] if prior else ():
                if source["url"].lower() != selection["url"].lower() or source["event"]["id"] != event:
                    continue
                for r in source["event"].get("remarks", []):
                    if (r["kind"], r["id"], r.get("version")) == (selection["kind"], selection["id"], selection["version"]):
                        source["event"]["remarks"] = [r]
                        return {"linked": [], "sources": [source]}
            return {"linked": [], "sources": []}
        if event := request.get("event"):
            prior = db.execute("SELECT result FROM lifecycle_receipts WHERE id=? AND request='pullWatchEvent'", (event,)).fetchone()
            page = remark_history(db, owner["thread"], request)
            if prior and not request.get("cursor") and not page["sources"]:
                page["sources"] = json.loads(prior[0])["sources"]
                for source in page["sources"]:
                    source["event"].pop("remarks", None)
            return page
        if ident:
            until = request.get("until", "")
            if (
                str(UUID(ident)) != ident
                or operation not in ("link", "unlink", "watch", "unwatch", "linkMany", "unlinkStates")
                or until not in ("", "checks", "merged")
            ):
                raise ValueError("invalid pull request action")
            revision = request.get("expectedRevision")
            intent = ["pullRequests", operation, request["reference"], until]
            if revision is not None:
                intent.append(revision)
            command = json.dumps(intent, separators=(",", ":"))
            prior = db.execute(
                "SELECT request,result FROM lifecycle_receipts WHERE id=?", (ident,)
            ).fetchone()
            if prior:
                return {
                    "linked": public_links(links),
                    "recorded": prior[0] == command,
                    "conflict": prior[0] != command,
                    "outcome": json.loads(prior[1]) if prior[0] == command else {},
                }
            if operation == "watch" and url and (results / f"delegation-{owner['thread']}.json").is_file():
                raise ValueError("delegated child conversations cannot own pull request watches")
            if operation == "watch" and (state.get("settledAt") or state.get("archivedAt")) and url:
                raise ValueError("open the conversation before starting a pull request watch")
            if not url and not batch:
                return {"linked": public_links(links)}
            if revision is not None and (not url or revision != link_revision(links.get(url.lower()))):
                return {"linked": public_links(links), "conflict": True}
            if operation == "linkMany":
                addresses = request["urls"]
            elif operation == "unlinkStates":
                addresses = [link["url"] for link in links.values() if link.get("snapshot", {}).get("state") in request["states"]]
            elif isinstance(url, str) and url:
                addresses = [url]
            else:
                raise ValueError("missing pull request address")
            added, removed = [], []
            for address in addresses:
                key = address.lower()
                if operation in ("unlink", "unlinkStates"):
                    if links.pop(key, None) is not None:
                        removed.append(address)
                elif operation != "unwatch" or key in links:
                    if key not in links:
                        added.append(address)
                    link = links.setdefault(key, {"number": int(address.rsplit("/", 1)[-1]), "url": address})
                    if snapshot := request.get("snapshot"):
                        observe_snapshot(link, snapshot)
                    if operation in ("watch", "unwatch"):
                        change_watch(link, operation, until, ident)
            if operation in ("link", "linkMany"):
                outcome["linkedUrls"] = added
            if operation in ("unlink", "unlinkStates"):
                outcome["unlinkedUrls"] = removed
            db.execute(
                "INSERT INTO lifecycle_receipts(id,request,result) VALUES (?,?,?)",
                (ident, command, json.dumps(outcome)),
            )
        changed = bool(ident)
        for snapshot in refresh:
            if (current := links.get(snapshot["url"].lower())) is not None:
                changed = observe_snapshot(current, snapshot) or changed
        if changed:
            if links:
                state["pullRequests"] = links
            else:
                state.pop("pullRequests", None)
            _save(db, state)
        return {"linked": public_links(links), "recorded": bool(ident), "outcome": outcome}
