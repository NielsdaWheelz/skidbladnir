"""Order the app's active and pinned shelves without editing a provider journal."""

from __future__ import annotations

import sqlite3
from contextlib import closing
from datetime import UTC, datetime, timedelta
from pathlib import Path

from ._app_history import open_history


def valid(key: str) -> bool:
    digits = key.removeprefix("0")
    return bool(digits) and all("a" <= ch <= "z" for ch in digits) and not digits.endswith("a")


def between(before: str, after: str) -> str | None:
    if before and not valid(before) or after and (not valid(after) or before >= after):
        return None
    prefix = ""
    if before.startswith("0") or after.startswith("0"):
        prefix = "0"
        before = before.removeprefix("0")
        after = after[1:] if after.startswith("0") else ""
    while True:
        a = ord(before[0]) - 97 if before else 0
        b = ord(after[0]) - 97 if after else 26
        if a == b:
            prefix += chr(97 + a)
            before, after = before[1:], after[1:]
        elif b - a > 1:
            return prefix + chr(97 + (a + b + 1) // 2)
        elif len(after) > 1:
            return prefix + after[0]
        else:
            prefix += chr(97 + a)
            before, after = before[1:], ""


def _digits(value: int, width: int) -> str:
    digits = []
    for _ in range(width):
        value, digit = divmod(value, 26)
        digits.append(chr(97 + digit))
    return "".join(reversed(digits))


def active_key(row: dict) -> str:
    state = row.get("lifecycle") or {}
    if key := state.get("activeOrderKey"):
        return key
    anchor = datetime.fromisoformat(row["createdAt"])
    if returned := state.get("unsettledAt"):
        anchor = max(anchor, datetime.fromisoformat(returned))
    ms = max(0, (anchor - datetime(1970, 1, 1, tzinfo=UTC)) // timedelta(milliseconds=1))
    return "0" + _digits(max(0, 26**10 - 1 - ms), 10) + "n"


def stored_keys(results: Path, environment: str, field: str) -> dict[str, str]:
    keys = {}
    for path in results.glob("conversation-*.sqlite3"):
        try:
            with closing(open_history(path)) as db:
                values = db.execute(
                    "SELECT a.thread,json_extract(l.body,?) FROM app a,lifecycle l WHERE a.environment=?",
                    ("$." + field, environment),
                ).fetchone()
                if values and values[1]:
                    keys[values[0]] = values[1]
        except (OSError, ValueError, sqlite3.Error):
            continue
    return keys


def sort_rows(rows: list[dict]) -> None:
    # Preserve the native pinned group's own relative order.
    pins = [r for r in rows if r.get("pinned")]
    native = [r for r in pins if not (r.get("lifecycle") or {}).get("pinnedAt")]
    app = [r for r in pins if (r.get("lifecycle") or {}).get("pinnedAt")]
    app.sort(
        key=lambda r: (
            -datetime.fromisoformat(r["createdAt"]).timestamp(),
            r["conversation"]["thread"],
        )
    )
    app.sort(
        key=lambda r: (
            r["lifecycle"].get("pinOrderKey") is None,
            r["lifecycle"].get("pinOrderKey", ""),
        )
    )
    active = [r for r in rows if not r.get("pinned")]
    active.sort(key=lambda r: (active_key(r), r["conversation"]["thread"]))
    rows[:] = app + native + active


def plan(rows: list[dict], move: dict, results: Path, environment: str) -> list[dict]:
    by_id = {r["conversation"]["thread"]: r for r in rows}
    moved, neighbor = move["thread"], move["neighbor"]
    row = by_id.get(moved)
    if not row or not row.get("lifecycle") or row["lifecycle"]["state"] != "active":
        return []
    pinned = bool(row.get("pinned"))
    field = "pinOrderKey" if pinned else "activeOrderKey"
    ids = [i for i, r in by_id.items() if bool(r.get("pinned")) == pinned]
    if ids != move["visible"] or neighbor not in ids:
        return []
    i, j = ids.index(moved), ids.index(neighbor)
    if abs(i - j) != 1:
        return []
    ids[i], ids[j] = ids[j], ids[i]
    writable = {
        k
        for k in ids
        if (s := by_id[k].get("lifecycle"))
        and s.get("state") == "active"
        and (not pinned or s.get("pinnedAt"))
    }
    if moved not in writable or pinned and neighbor not in writable:
        return []
    stored = stored_keys(results, environment, field)
    reserved = {k for t, k in stored.items() if t not in ids}
    keys = {k: stored.get(k, "") if pinned else active_key(by_id[k]) for k in ids}
    before, after = (keys[ids[j - 1]] if j else ""), (keys[ids[j + 1]] if j + 1 < len(ids) else "")
    key = between(before, after) if (not j or before) and (j + 1 == len(ids) or after) else None
    while key and key in reserved:
        key = between(key, after)
    if key is not None:
        assignments = {moved: key}
    else:
        # A keyless frozen native pin stays at the end of the pinned block.
        spread = [k for k in ids if k in writable or keys[k]]
        count = len(spread) + len(reserved)
        width = 2
        while 26**width <= (count + 1) * 2:
            width += 1
        choices = []
        for n in range(1, count + 1):
            value = (2 * n * 26**width + count + 1) // (2 * (count + 1))
            key = _digits(value + (value % 26 == 0), width)
            if key not in reserved:
                choices.append(key)
        assignments = {k: v for k, v in zip(spread, choices, strict=False) if stored.get(k) != v}
    if any(k not in writable for k in assignments):
        return []
    return [{"thread": k, "key": v, "previous": stored.get(k, "")} for k, v in assignments.items()]
