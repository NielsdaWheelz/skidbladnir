"""Identify the reset time of a native Codex rate-limit window."""

from collections.abc import Mapping
from datetime import UTC, datetime


def codex_quota_reset(snapshot: dict[str, object]) -> datetime | None:
    resets: set[int] = set()
    for key in ("primary", "secondary"):
        window = snapshot.get(key)
        if window is None:
            continue
        if not isinstance(window, Mapping):
            return None
        used = window.get("usedPercent")
        if type(used) is not int:
            return None
        if used >= 100:
            reset = window.get("resetsAt")
            if type(reset) is not int:
                return None
            resets.add(reset)
    if len(resets) != 1:
        return None
    try:
        return datetime.fromtimestamp(resets.pop(), UTC)
    except (OverflowError, OSError, ValueError):
        return None
