"""Local destinations in visible assistant Markdown. No target is accessed here."""

from __future__ import annotations

import json
import re
import unicodedata
from urllib.parse import unquote

from markdown_it import MarkdownIt


class _LinkParser(MarkdownIt):
    def normalizeLink(self, url: str) -> str:
        # Keep URI punctuation distinguishable from an escaped filename character.
        return url

    def validateLink(self, url: str) -> bool:
        # This parser extracts destinations and never renders a clickable URL.
        return url.lower().startswith("file:///") or super().validateLink(url)


_MARKDOWN = _LinkParser("commonmark")
# App-history has a 256 KiB wire limit. Reserve room for the separately
# bounded 20,000 characters of escaped text, message addresses, and cursor.
PAGE_BYTES = 96 << 10


def _destination(target: str) -> str:
    path, fragment, anchor = target.partition("#")
    if fragment and not re.fullmatch(r"L[1-9]\d*(?:C[1-9]\d*)?(?:-L?[1-9]\d*(?:C[1-9]\d*)?)?", anchor):
        return ""
    if path.lower().startswith("file:///"):
        path = path[len("file://"):]
    elif path.lower().startswith("sandbox:///"):
        path = path[len("sandbox://"):]
    elif path.lower().startswith("sandbox:"):
        path = path[len("sandbox:"):]
    if not path.startswith("/") or path.startswith("//") or "?" in path:
        return ""
    path = re.sub(r":[1-9]\d*(?::[1-9]\d*)?$", "", path)
    if re.search(r"%(?![0-9a-fA-F]{2})", path):
        return ""
    try:
        path = unquote(path, errors="strict")
    except UnicodeDecodeError:
        return ""
    if path.startswith("//") or any(unicodedata.category(c) in {"Cc", "Cf"} for c in path):
        return ""
    return path


def links(markdown: str) -> list[tuple[str, str]]:
    if "[" not in markdown and "<" not in markdown:
        return []
    result = []
    destinations = {}
    for block in _MARKDOWN.parse(markdown):
        target, label = "", []
        for token in block.children or ():
            if token.type == "link_open":
                href = str(token.attrGet("href") or "")
                if href not in destinations:
                    destinations[href] = _destination(href)
                target = destinations[href]
                label = []
            elif token.type == "link_close":
                if target and (name := "".join(label).strip()):
                    result.append((name, target))
                target = ""
            elif target and token.type in {"text", "code_inline"}:
                label.append(token.content)
            elif target and token.type in {"softbreak", "hardbreak"}:
                label.append(" ")
    return result


def catalog(files, revision):
    # Reference-style Markdown can repeat a long destination many times.
    indices = {path: i for i, path in enumerate(dict.fromkeys(path for _, path in files))}
    return {"revision": revision, "paths": list(indices), "entries": [[name, indices[path]] for name, path in files]}


def page(catalog, start, budget, *, single=False):
    result = []
    entries = catalog["entries"]
    for i in range(start, len(entries)):
        label, dest = entries[i]
        path = catalog["paths"][dest]
        link = {"index": i, "label": label, "itemRevision": catalog["revision"], "destination": path}
        # A single enormous label must not strand subsequent offers. The
        # transcript retains every character. The descriptor still selects by index.
        size = len(json.dumps(link, ensure_ascii=False).encode()) + 2
        if size > PAGE_BYTES:
            if len(label) > 1024:
                link["label"] = f"{label[:1024]}… ({len(label)} characters)"
            size = len(json.dumps(link, ensure_ascii=False).encode()) + 2
            if size > PAGE_BYTES:
                del link["destination"]
                link["label"] += f" (unavailable: {len(path.encode())}-byte destination exceeds the single-link page)"
                size = len(json.dumps(link, ensure_ascii=False).encode()) + 2
        if size > budget:
            break
        result.append(link)
        budget -= size
        if single:
            break
    return result, budget


def project(row, catalog, index=None):
    # Leave room inside the existing 896 KiB live block budget for its source
    # address. Larger catalogs are listed completely by saved-history pagination.
    links, _ = page(catalog, index or 0, (896 << 10) - 4096, single=index is not None)
    if links:
        row["linkedFiles"] = links
    total = len(catalog["entries"])
    if index is None and len(links) < total:
        row["linkedFileNotice"] = f"showing {len(links)} of {total} linked files. open saved history for files {len(links)+1}–{total}."
