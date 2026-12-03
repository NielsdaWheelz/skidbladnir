"""A generated HTML document belongs to the native call that published it."""

from __future__ import annotations

import asyncio
import hashlib
import json
import sys
import unicodedata
from pathlib import Path
from typing import TYPE_CHECKING, Any
from uuid import uuid4

from . import _html_preview

if TYPE_CHECKING:
    from ._app_history import AppHistory
    from .worker import Worker


class PublishedCall(dict[str, Any]):
    """A provider tool item whose output may have committed while it was displayed."""

    def __init__(self, row: dict[str, Any], call: str):
        super().__init__(row)
        self.call = call


def retain(history: AppHistory, row: PublishedCall) -> None:
    identity = (history.session, row["source"]["turn"], row.call)
    saved = history.db.execute(
        "SELECT reference,sha256,size,item FROM published_html WHERE session=? AND turn=? AND call_id=?",
        identity,
    ).fetchone()
    if saved is None:
        return
    reply, sha, size, item = saved
    if item is not None and item != row["id"]:
        return
    ref = json.loads(reply)["htmlRender"]
    revision = hashlib.sha256((ref["attachmentId"] + sha).encode()).hexdigest()
    if item is None:
        # Transfer byte custody in the host's existing observation transaction.
        history.db.execute(
            """INSERT INTO figure_bytes SELECT session,?,?,0,document FROM published_html
               WHERE session=? AND turn=? AND call_id=?""", (row["id"], revision, *identity),
        )
        history.db.execute(
            "UPDATE published_html SET item=?,document=NULL WHERE session=? AND turn=? AND call_id=?",
            (row["id"], *identity),
        )
    title = ref["title"]
    row["visibleText"] = title
    row["figures"] = [{"kind": "html", "ordinal": 0, "label": title}]
    manifest = [{"ordinal": 0, "length": size, "sha256": sha, "mimeType": "text/html"}]
    history._insert_detail(row, title, revision=revision, private={"assetManifest": manifest})


async def render(
    worker: Worker, operation: str, args: dict[str, Any], root: str, call: str,
) -> dict[str, Any]:
    history = worker.conversation.history
    if history is None:
        return {"error": "The conversation changed."}
    preview = operation == "html_preview"
    allowed = {"width", "appearance"} if preview else {"title", "height"}
    if args.keys() - allowed - {"html", "path"}:
        return {"error": "Unexpected HTML tool argument."}
    if ("html" in args) == ("path" in args):
        return {"error": "Pass exactly one of html or path."}
    source = "html" if "html" in args else "path"
    if not isinstance(args[source], str):
        return {"error": "Pass an HTML string or an absolute HTML path."}

    identity = (history.session, root, call)
    title = args.get("title", "")
    height = args.get("height", 0)
    digest = hashlib.sha256(json.dumps(args, sort_keys=True).encode()).hexdigest()
    if preview:
        if type(args.get("width", 728)) is not int or args.get("appearance", "dark") not in ("light", "dark"):
            return {"error": "Choose an integer width and a light or dark appearance."}
    else:
        if (not isinstance(title, str) or not 1 <= len(title.encode("utf-16-le")) // 2 <= 200
                or type(height) is not int):
            return {"error": "Choose a title of 1 to 200 UTF-16 units and an integer height in CSS pixels."}
        previous = history.db.execute(
            "SELECT digest,reference FROM published_html WHERE session=? AND turn=? AND call_id=?",
            identity,
        ).fetchone()
        if previous:
            return json.loads(previous[1]) if previous[0] == digest else {"error": "The tool call changed."}

    def roots() -> tuple[str, ...] | None:
        if (worker.provider.delegation_modes() or {}).get("permission") == "Full access":
            return None
        workspace = worker.provider.review_workspace
        return (workspace, *worker.additional_directories) if workspace else ()

    allowed = roots()
    if source == "path" and allowed is not None:
        return {"error": "Only full-access sessions may provide a path. Pass inline HTML."}
    lib = Path(sys.executable).resolve().parent.parent / "libexec"
    proc = await asyncio.create_subprocess_exec(
        lib / "skid-workflow-node", lib / "skid-document-text.cjs", "-", "-", "published-html",
        stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.DEVNULL,
    )
    try:
        data, _ = await proc.communicate(json.dumps({
            source: args[source], "privateRoot": str(worker.results.parent), "allowedRoots": allowed, "preview": preview,
        }, ensure_ascii=False).encode())
    finally:
        if proc.returncode is None:
            proc.kill()
            await proc.wait()
    if proc.returncode:
        return {"error": "Could not prepare the HTML document."}
    page = json.loads(data)
    if "error" in page:
        return {"error": page["error"]}
    def current() -> bool:
        return (
            worker.conversation.history is history and worker.provider.connected
            and not worker.closed.is_set() and not worker.retiring and worker.provider.root_id == root
            and roots() == allowed
        )

    changed = {"error": "The calling turn or its permissions changed."}
    if not current():
        return changed
    if preview:
        try:
            capture = await _html_preview.preview(page["html"], args.get("width", 728), args.get("appearance", "dark"))
        except (RuntimeError, ValueError, OSError) as error:
            return {"error": str(error)}
        if page["missing"]:
            capture["missingImages"] = page["missing"]
        return capture if current() else changed

    document = page["html"].encode()
    # Keep joiners used by writing systems and emoji. Bidi controls can reorder adjacent UI text.
    title = "".join(
        " " if unicodedata.category(c) in {"Cc", "Zl", "Zp"} or c in "\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069" else c
        for c in title
    ).strip() or "HTML"
    ref: dict[str, Any] = {
        "attachmentId": str(uuid4()), "title": title, "height": min(2000, max(80, height)),
    }
    if heights := await _html_preview.measure(page["html"]):
        ref["heights"] = heights
    if not current():
        return changed
    reply = {"htmlRender": ref, "message": "Shown in this conversation. Reply with what the page doesn't already say."}
    with history.db:
        history.db.execute(
            "INSERT INTO published_html VALUES (?,?,?,?,?,?,?,NULL,?) ON CONFLICT(session,turn,call_id) DO NOTHING",
            (*identity, digest, json.dumps(reply, ensure_ascii=False), hashlib.sha256(document).hexdigest(), len(document), document),
        )
        stored, saved = history.db.execute(
            "SELECT digest,reference FROM published_html WHERE session=? AND turn=? AND call_id=?", identity,
        ).fetchone()
    return json.loads(saved) if stored == digest else {"error": "The tool call changed."}
