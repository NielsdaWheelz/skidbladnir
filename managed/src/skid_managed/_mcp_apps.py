"""An MCP app document and its live authority belong to one native tool call."""

from __future__ import annotations

import asyncio
import base64
import binascii
import hashlib
import json
import sqlite3
from contextlib import closing
from pathlib import Path
from typing import TYPE_CHECKING

from .errors import AgentRuntimeError, ProtocolDefect

if TYPE_CHECKING:
    from ._app_history import AppHistory
    from .worker import Worker

MAX_HTML = 5 * 1024 * 1024
CHUNK = 48 * 1024


def _document(contents: list, uri: str) -> tuple[bytes, dict] | None:
    for part in contents:
        if not isinstance(part, dict) or part.get("uri", uri) != uri:
            continue
        mime = part.get("mimeType")
        if (
            not isinstance(mime, str)
            or "".join(mime.lower().split()) != "text/html;profile=mcp-app"
        ):
            continue
        try:
            if isinstance(text := part.get("text"), str) and len(text) <= MAX_HTML:
                data = text.encode()
            elif isinstance(blob := part.get("blob"), str) and len(blob) <= (MAX_HTML + 2) // 3 * 4:
                data = base64.b64decode(blob, validate=True)
                text = data.decode()
            else:
                return None
        except (binascii.Error, UnicodeError):
            return None
        if not text.strip() or len(data) > MAX_HTML:
            return None
        meta = part.get("_meta")
        ui = meta.get("ui") if isinstance(meta, dict) else None
        return data, ui if isinstance(ui, dict) else {}
    return None


def retain(
    history: AppHistory,
    *,
    turn: str,
    item: str,
    server: str,
    tool: str,
    uri: str,
    arguments: dict,
    result: dict,
    contents: list,
    call: str | None = None,
    environment: str | None = None,
    registration: str | None = None,
    title: str | None = None,
) -> bool:
    if (
        not turn
        or not item
        or not server
        or not tool
        or not uri.startswith("ui://")
        or result.get("isError")
    ):
        return False
    captured = _document(contents, uri)
    if captured is None:
        return False
    data, ui = captured
    # The client receives only the call's app payload. Provider routing stays on the host.
    meta = {
        "title": title or tool,
        "server": server,
        "tool": tool,
        "resourceUri": uri,
        "arguments": arguments,
        "toolResult": result,
        "size": len(data),
        "sha256": hashlib.sha256(data).hexdigest(),
        "permissions": ui.get("permissions", {}),
        "csp": ui.get("csp", {}),
    }
    encoded = json.dumps(meta, ensure_ascii=False, separators=(",", ":"), allow_nan=False)
    # The entire initialization message must fit the existing review transport.
    if len(encoded.encode()) > 960 * 1024:
        return False
    key = [
        history.thread,
        history.session,
        history.native,
        turn,
        item,
        server,
        tool,
        uri,
        call or item,
    ]
    ident = hashlib.sha256(
        json.dumps(key, separators=(",", ":")).encode() + encoded.encode()
    ).hexdigest()
    with history.db:
        history.db.execute(
            "INSERT OR IGNORE INTO mcp_apps(id,session,turn,item,call,environment,registration,metadata,document) "
            "VALUES(?,?,?,?,?,?,?,?,?)",
            (
                ident,
                history.session,
                turn,
                item,
                call or item,
                environment,
                registration,
                encoded,
                data,
            ),
        )
    return history.db.execute(
        "SELECT id FROM mcp_apps WHERE session=? AND turn=? AND item=?",
        (history.session, turn, item),
    ).fetchone() == (ident,)


def offer(
    db: sqlite3.Connection, thread: str, session: int, turn: str, item: str
) -> dict[str, str] | None:
    row = db.execute(
        """SELECT id,json_extract(metadata,'$.title') FROM mcp_apps
           WHERE session=? AND turn=? AND item=?""",
        (session, turn, item),
    ).fetchone()
    return {"id": row[0], "thread": thread, "title": row[1]} if row else None


def saved(results: Path, environment: str, thread: str, ident: str, request: dict) -> dict:
    from ._app_history import _path, open_history

    path = _path(results, thread)
    if not path.exists():
        return {"state": "missing"}
    with closing(open_history(path)) as db:
        if db.execute("SELECT environment,thread FROM app").fetchall() != [(environment, thread)]:
            return {"state": "missing"}
        method = request.get("method")
        if method == "open":
            row = db.execute("SELECT metadata FROM mcp_apps WHERE id=?", (ident,)).fetchone()
            return {"state": "ok", "result": json.loads(row[0])} if row else {"state": "missing"}
        if method == "document":
            offset = request["params"].get("offset")
            if type(offset) is not int or offset < 0 or offset >= MAX_HTML:
                return {"state": "invalid"}
            row = db.execute(
                "SELECT substr(document,?,?) FROM mcp_apps WHERE id=? AND length(document)>?",
                (offset + 1, CHUNK, ident, offset),
            ).fetchone()
            return (
                {"state": "ok", "result": {"data": base64.b64encode(row[0]).decode()}}
                if row
                else {"state": "missing"}
            )
        return {"state": "invalid"}


async def live(worker: Worker, thread: str, ident: str, request: dict) -> dict:
    history = worker.conversation.history
    if not history or history.thread != thread or not worker.provider.connected:
        return {"state": "stopped"}
    row = history.db.execute(
        """SELECT a.session,a.turn,a.item,a.call,a.environment,a.registration,
                  json_extract(a.metadata,'$.server'),json_extract(a.metadata,'$.tool'),
                  json_extract(a.metadata,'$.resourceUri') FROM mcp_apps a WHERE a.id=?""",
        (ident,),
    ).fetchone()
    if not row:
        return {"state": "missing"}
    if row[0] != history.session or worker.provider.thread_id != history.native:
        return {"state": "stopped"}
    dispatch = getattr(worker.provider, "mcp_app_request", None)
    if dispatch is None:
        return {"state": "unsupported"}
    source = {
        "native": history.native,
        "turn": row[1],
        "item": row[2],
        "call": row[3],
        "server": row[6],
        "tool": row[7],
        "resourceUri": row[8],
    }
    if row[4] is not None:
        source["serverEnvironment"] = row[4]
    if row[5] is not None:
        source["registration"] = row[5]
    method, params = request["method"], request["params"]
    if method == "app/authorize" and params or method == "ui/update-model-context" and (
        not isinstance(params, dict) or bool(params.keys() - {"content", "structuredContent"})
    ):
        return {"state": "invalid"}
    try:
        async with asyncio.timeout(20):
            if method in ("app/authorize", "ui/update-model-context"):
                await dispatch(source, "app/authorize", {})
                if worker.conversation.history is not history or history.session != row[0] or not worker.provider.connected:
                    return {"state": "stopped"}
                if not history.db.execute("SELECT 1 FROM mcp_apps WHERE id=? AND session=?", (ident, history.session)).fetchone():
                    return {"state": "missing"}
                value = {}
                if method == "ui/update-model-context":
                    from . import _mcp_app_context
                    try:
                        value = _mcp_app_context.update(history, ident, params)
                    except ValueError:
                        return {"state": "invalid"}
            else:
                value = await dispatch(source, method, params)
    except PermissionError:
        return {"state": "denied"}
    except (
        AgentRuntimeError,
        ProtocolDefect,
        KeyError,
        TypeError,
        AttributeError,
        IndexError,
        ValueError,
        RuntimeError,
        OSError,
    ):
        return {"state": "unavailable"}
    return {"state": "ok", "mcp_app_result": value}
