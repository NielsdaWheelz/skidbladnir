"""Stable T3 plan export, ported from proposedPlanText.ts and apps/web/src/proposedPlan.ts.

Copyright (c) 2026 T3 Tools Inc. See _proposed_plan_LICENSE.
"""

import base64
import hashlib
import re
from typing import Any

# ECMAScript WhiteSpace and LineTerminator, used by String.trimEnd/trim.
_SPACE = "\t\n\v\f\r \xa0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000\ufeff"
_PAGE = 32 * 1024


def plan_block(block: dict[str, Any]) -> bool:
    source = block["source"]
    return source.get("kind") == "item" and (source.get("provider"), source.get("itemKind")) in {
        ("codex", "plan"), ("claude", "proposed_plan")
    }


def _filename(markdown: str) -> str:
    fence = ""
    comment = False
    for line in re.split(r"\r?\n", markdown.removeprefix("\ufeff")):
        match = re.fullmatch(r" {0,3}(\x60{3,}|~{3,})([^\r\n\u2028\u2029]*)", line)
        marker, info = match.groups() if match else ("", "")
        if fence:
            if marker.startswith(fence) and not info.strip(_SPACE):
                fence = ""
            continue
        if comment or re.match(r"^ {0,3}<!--", line):
            comment = "-->" not in line
            continue
        if marker and (marker[0] != "\x60" or "\x60" not in info):
            fence = marker
            continue
        heading = re.fullmatch(r" {0,3}#{1,6}(?:([ \t][^\r\n\u2028\u2029]*))?", line)
        if heading:
            title = re.sub(r"[ \t]#+[ \t]*$", "", heading[1] or "").strip(_SPACE)
            if title:
                title = re.sub(r"[\x60'\".,!?()\[\]{}]+", "", title.lower())
                slug = re.sub(r"[^a-z0-9]+", "-", title).strip("-")
                return (slug or "plan") + ".md"
    return "plan.md"


def export_plan(block: dict[str, Any], selection: dict[str, str]) -> tuple[str, str]:
    text = block.get("visibleText")
    if (
        not plan_block(block) or block.get("detail") != selection or not isinstance(text, str)
        or hashlib.sha256(text.encode()).hexdigest() != selection["revision"]
    ):
        raise ValueError("selected proposed plan is unavailable")
    return _filename(text), text.rstrip(_SPACE) + "\n"


def export_page(block: dict[str, Any], selection: dict[str, str], offset: int) -> dict[str, Any]:
    filename, markdown = export_plan(block, selection)
    contents = markdown.encode()
    if type(offset) is not int or not 0 <= offset < len(contents) or offset % _PAGE:
        raise ValueError("invalid proposed plan offset")
    return {
        "filename": filename,
        "length": len(contents),
        "sha256": hashlib.sha256(contents).hexdigest(),
        "offset": offset,
        "data": base64.b64encode(contents[offset:offset + _PAGE]).decode("ascii"),
    }
