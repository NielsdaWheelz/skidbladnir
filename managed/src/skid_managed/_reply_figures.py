"""Figures belong to one immutable revision of a finished native item."""

from __future__ import annotations

import asyncio
import base64
import hashlib
import json
import re
from functools import lru_cache

from markdown_it import MarkdownIt

from . import _linked_files

_MARKDOWN = MarkdownIt("commonmark")
_PAGE = 32768
_LIMIT = 64 << 20
_RENDER_LOCK = asyncio.Lock()


def diagrams(markdown: str) -> list[str]:
    if "mermaid" not in markdown or ("```" not in markdown and "~~~" not in markdown):
        return []
    lines = re.split(r"(?<=\n)|(?<=\r)(?!\n)", markdown)
    figures = []
    for token in _MARKDOWN.parse(markdown):
        if (
            token.type != "fence"
            or not token.map
            or token.info.split(maxsplit=1)[:1] != ["mermaid"]
        ):
            continue
        start, end = token.map
        code = token.content.split("\n")
        # CommonMark also returns a fence token for an unclosed block. A true
        # closer consumes a separate source line absent from its parsed body.
        if code[-1] or end - start != len(code) + 1:
            continue
        closer = lines[end - 1].rstrip("\r\n")
        if not re.fullmatch(
            r"[ \t>]*" + re.escape(token.markup[0]) + "{" + str(len(token.markup)) + ",}[ \t]*",
            closer,
        ):
            continue
        parts = []
        for lineno, body in enumerate(code[:-1], start + 1):
            line = lines[lineno]
            text = line.rstrip("\r\n")
            # markdown-it removes container indentation and normalizes NUL
            # and CRLF. Keep the original code bytes and its line endings.
            if body and text.replace("\0", "\ufffd").endswith(body):
                body = text[-len(body) :]
            parts.append(body + line[len(text) :])
        figures.append("".join(parts))
    return figures


class ReplyMarkdown(dict):
    def __init__(self, row, markdown, sources, files):
        super().__init__(row)
        self.markdown = markdown
        self.sources = sources
        self.files = files
        self.completed_here = False
        self.link_catalog: dict | None = None


def assistant(row, markdown: str, *, visible_markdown: str | None = None):
    sources = diagrams(markdown)
    files = []
    if row["source"]["itemKind"] in {"agentMessage", "assistant"}:
        files = _linked_files.links(markdown)
        if files and visible_markdown is not None and visible_markdown != markdown:
            # Codex hides directive attributes. Only offer destinations that
            # occur in both the original source and the visible Markdown.
            authored = set(files)
            files = [link for link in _linked_files.links(visible_markdown) if link in authored]
    if not sources and not files:
        return row
    return ReplyMarkdown(row, markdown, sources, files)


def image_manifest(images):
    return [
        {
            "ordinal": n,
            "mimeType": mime,
            "length": len(data),
            "sha256": hashlib.sha256(data).hexdigest(),
        }
        for n, mime, data in images
    ]


def retained(history, row, *, imported=False):
    """Persist the small detail manifest and its exact bytes in the message transaction."""
    from ._published_html import PublishedCall, retain

    if isinstance(row, PublishedCall):
        retain(history, row)
        return
    if isinstance(row, ReplyMarkdown):
        markdown = row.markdown
        figures = [
            {
                "kind": "diagram",
                "ordinal": i,
                "label": next(
                    (s.strip()[:100] for s in source.splitlines() if s.strip()), "mermaid"
                ),
            }
            for i, source in enumerate(row.sources)
        ]
        revision = hashlib.sha256(markdown.encode()).hexdigest()
        private = {}
    elif images := getattr(row, "images", None):
        markdown = row["visibleText"]
        manifest = image_manifest(images)
        revision = hashlib.sha256(
            json.dumps([markdown, manifest], ensure_ascii=False, separators=(",", ":")).encode()
        ).hexdigest()
        figures = [
            {"kind": "image", "ordinal": m["ordinal"], "label": f"image {m['ordinal'] + 1}"}
            for m in manifest
        ]
        private = {"assetManifest": manifest}
    else:
        return
    # Codex legacy item-N is a position local to its original turn.
    origin = row["source"]
    if origin["provider"] == "codex" and re.fullmatch(r"item-\d+", origin["item"]):
        if not origin.get("cutoff"):
            return
        revision = hashlib.sha256(json.dumps([origin["turn"], revision]).encode()).hexdigest()
    if images := getattr(row, "images", None):
        history.db.executemany(
            "INSERT OR IGNORE INTO figure_bytes VALUES(?,?,?,?,?)",
            ((history.session, row["id"], revision, n, data) for n, _, data in images),
        )
    if isinstance(row, ReplyMarkdown) and row.files:
        row.link_catalog = None
        row.pop("linkedFiles", None)
        row.pop("linkedFileNotice", None)
        if not imported and history.local_reply(row, revision):
            row.link_catalog = _linked_files.catalog(row.files, revision)
            row.link_catalog.update(thread=history.thread, environment=history.environment)
        if not figures:
            if not row.link_catalog:
                return
            # Only diagram reads need raw source. Keep hidden Codex directives
            # out of the public detail while retaining the raw Markdown revision.
            markdown = row["visibleText"]
    if figures:
        row["figures"] = figures
    history._insert_detail(row, markdown, revision=revision, private=private)
    if isinstance(row, ReplyMarkdown) and row.link_catalog:
        _linked_files.project(row, row.link_catalog)


@lru_cache(maxsize=2)
def _render(source):
    from ._file_preview import render_mermaid

    return render_mermaid(source)


async def page(history, detail, selection, pick):
    kind, ordinal, offset, view = (
        pick.get("kind"),
        pick.get("ordinal"),
        pick.get("offset", 0),
        pick.get("view", ""),
    )
    if (
        kind not in ("image", "diagram", "html")
        or type(ordinal) is not int
        or ordinal < 0
        or type(offset) is not int
        or offset < 0
        or offset % _PAGE
        or view not in ("", "source")
        or kind in ("image", "html")
        and view
    ):
        return None
    if not any(f["kind"] == kind and f["ordinal"] == ordinal for f in detail.get("figures", ())):
        return None
    result = {"kind": kind, "ordinal": ordinal, "offset": offset, "status": "rendered"}
    if detail.get("superseded"):
        result["superseded"] = True
    if kind == "diagram":
        sources = diagrams(detail["visibleText"])
        if ordinal >= len(sources):
            return None
        source = sources[ordinal]
        data = source.encode()
        if view == "source":
            mime = "text/plain; charset=utf-8"
        else:
            if not offset and len(data) <= _PAGE:
                result["source"] = source
            async with _RENDER_LOCK:
                status, data = await asyncio.to_thread(_render, source)
            if status != "rendered":
                reason = {
                    "invalid": "invalid mermaid",
                    "limited": "diagram exceeds rendering limits",
                    "unavailable": "diagram renderer unavailable",
                }.get(status)
                return {**result, "status": status, "reason": reason} if reason else None
            mime = "image/svg+xml"
        total = len(data)
        digest = hashlib.sha256(data).hexdigest()
        chunk = data[offset : offset + _PAGE]
    else:
        meta = next((m for m in detail.get("assetManifest", []) if m["ordinal"] == ordinal), None)
        if not meta:
            return None
        mime, total, digest = meta["mimeType"], meta["length"], meta["sha256"]
        stored = history.db.execute(
            """SELECT length(b.content), substr(b.content,?,?) FROM figure_bytes b
               JOIN sessions s ON s.id=b.session WHERE s.native=? AND b.item=? AND b.revision=? AND b.ordinal=?""",
            (
                offset + 1,
                _PAGE,
                selection["sourceThreadId"],
                selection["sourceItemId"],
                selection["revision"],
                ordinal,
            ),
        ).fetchall()
        if len(stored) != 1 or stored[0][0] != total:
            return None
        chunk = stored[0][1]
    if total > (25 << 20 if kind == "html" else _LIMIT):
        return {**result, "status": "limited", "reason": "figure exceeds transfer limit"}
    if offset > total or offset == total and offset != 0:
        return None
    return {
        **result,
        "mimeType": mime,
        "length": total,
        "sha256": digest,
        "data": base64.b64encode(chunk).decode("ascii"),
    }
