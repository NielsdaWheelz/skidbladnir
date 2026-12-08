"""Bounded labels supplied by an exact provider visit."""

import re
from typing import TypedDict


class Selection(TypedDict, total=False):
    model: str
    effort: str


_CONTROL = re.compile(r"[\x00-\x1f\x7f-\x9f\u061c\u200e\u200f\u2028-\u202e\u2066-\u2069]")


def _label(value: object, maximum: int) -> str:
    if not isinstance(value, str) or not value.strip() or _CONTROL.search(value):
        return ""
    try:
        if len(value.encode()) <= maximum:
            return value
    except UnicodeError:
        pass
    return ""


def selection(model: object, effort: object) -> Selection:
    settings: Selection = {}
    if value := _label(model, 256):
        settings["model"] = value
    if value := _label(effort, 32):
        settings["effort"] = value
    return settings
