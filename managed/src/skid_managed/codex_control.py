"""Identify the reset time of a native Codex rate-limit window."""

import re
from collections.abc import Mapping
from datetime import UTC, datetime


def codex_quota_reset(snapshot: dict[str, object]) -> datetime | None:
    resets: set[int] = set()
    for key in ("primary", "secondary", "individualLimit"):
        window = snapshot.get(key)
        if window is None:
            continue
        if not isinstance(window, Mapping):
            return None
        percent = window.get("remainingPercent" if key == "individualLimit" else "usedPercent")
        if not isinstance(percent, (int, float)) or isinstance(percent, bool):
            return None
        if percent <= 0 if key == "individualLimit" else percent >= 100:
            reset = window.get("resetsAt")
            if type(reset) is not int or not 0 < reset < 253402300800:
                return None
            resets.add(reset)
    if not resets:
        return None
    try:
        return datetime.fromtimestamp(max(resets), UTC)
    except (OverflowError, OSError, ValueError):
        return None


def codex_message_reset(message: object, stopped: datetime) -> int | None:
    """Codex prints a native rejection's reset in its own local zone, rounded down to a minute."""
    if not isinstance(message, str):
        return None
    match = re.search(
        r"[Tt]ry again at (?:([A-Z][a-z]{2}) (\d{1,2})(?:st|nd|rd|th), (\d{4}) )?(\d{1,2}):(\d{2}) ([AP]M)\.",
        message,
    )
    if not match:
        return None
    month, day, year, hour, minute, meridiem = match.groups()
    today = stopped.astimezone().date()
    months = ("Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec")
    if not 1 <= int(hour) <= 12:
        return None
    try:
        local = datetime(
            int(year) if year else today.year,
            months.index(month) + 1 if month else today.month,
            int(day) if day else today.day,
            int(hour) % 12 + 12 * (meridiem == "PM"),
            int(minute),
        )
        # Use the later instant at an ambiguous local time and the first minute past the reset.
        when = max(local.replace(fold=fold).timestamp() for fold in (0, 1)) + 60
    except (OverflowError, OSError, ValueError):
        return None
    return int(when) if when > stopped.timestamp() else None
