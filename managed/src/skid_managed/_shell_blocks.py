"""Offer completed assistant fences to the operator at the thread's current checkout."""

import asyncio
import hashlib
import json
import re
import unicodedata
from pathlib import Path

from markdown_it import MarkdownIt

from . import _provider_controls as native_controls
from ._prompt_edit import same_visit
from .errors import AgentRuntimeError

_MARKDOWN = MarkdownIt("commonmark")
_LANGUAGES = {"sh", "bash", "zsh", "fish", "shell", "powershell", "pwsh"}


def commands(markdown: str) -> list[str]:
    if "```" not in markdown and "~~~" not in markdown:
        return []
    lines = re.split(r"(?<=\n)|(?<=\r)(?!\n)", markdown)
    result = []
    for token in _MARKDOWN.parse(markdown):
        if token.type != "fence" or not token.map:
            continue
        language = token.info.split(maxsplit=1)
        if not language or language[0] not in _LANGUAGES:
            continue
        begin, end = token.map
        # One parsed content line and a real closer. The parser understands nested
        # quotes/lists, shorter literal fences and both delimiter characters.
        if end != begin + 3 or not token.content.endswith("\n"):
            continue
        closer = lines[end - 1].strip(" \t\r\n>").rstrip()
        if (
            "\0" in lines[begin + 1]
            or not lines[begin + 1].endswith("\n")
            or len(closer) < len(token.markup)
            or set(closer) != {token.markup[0]}
        ):
            continue
        line = token.content[:-1]
        if any(unicodedata.category(c) in {"Cc", "Cf"} for c in line):
            continue
        command = line.strip()
        if command and not command.endswith("\\"):
            result.append(command)
    return result


def checkout(worker):
    if not worker.can_receive or worker.retiring or not worker.provider.review_workspace:
        return None
    try:
        path = Path(worker.provider.review_workspace).resolve(strict=True)
        if not path.is_dir():
            return None
        stat = path.stat()
    except OSError:
        return None
    return str(path), stat.st_dev, stat.st_ino


def offers(history, epoch, turn, item, location, origin=None, scope_account=None):
    if not location:
        return []
    rows = history.db.execute(
        """SELECT s.native,s.account,m.source,m.body FROM messages m JOIN sessions s ON s.id=m.session
           WHERE m.turn=? AND m.item=? AND (m.role='assistant' OR m.kind='assistant_message') AND (? IS NULL OR s.native=? AND s.account=?)""",
        (turn, item, origin, origin, scope_account),
    )
    result = []
    for native, account, source, body in rows:
        for index, command in enumerate(json.loads(source).get("shellLines", [])):
            scope = [
                history.thread,
                epoch,
                native,
                account,
                turn,
                item,
                hashlib.sha256(body.encode()).hexdigest(),
                index,
                command,
                location,
            ]
            digest = hashlib.sha256(
                json.dumps(scope, ensure_ascii=False, separators=(",", ":")).encode()
            ).hexdigest()
            result.append(
                dict(turn=turn, item=item, id=digest, command=command, checkout=location[0])
            )
    return result


async def describe(worker, rows, native, epoch):
    history = worker.conversation.history
    if not history or not same_visit(worker, history, native, epoch):
        return rows
    location = checkout(worker)
    if not location:
        return rows
    result = []
    for row in rows:
        source = row["source"]
        if (
            source.get("itemKind") not in {"assistant", "agentMessage", "assistant_message"}
            or source.get("thread") != native
            or source.get("nativeThread")
            or not (row.get("shellLines") or source.get("cutoff"))
        ):
            result.append(row)
            continue
        origin, account = source.get("originThread", native), source.get("account")
        turn, item = source["turn"], source["item"]
        saved = offers(history, epoch, turn, item, location, origin, account)
        if not saved and source.get("cutoff") and commands(row["visibleText"]):
            # Old history kept the displayed text. Verify the original completed
            # item: display escaping can conceal a control character in a fence.
            saved = await restore(worker, history, row, origin, account, location, native, epoch)
        visible = [pick for pick in saved if pick["command"] in row["visibleText"]]
        result.append({**row, "shellCommands": visible} if visible else row)
    return result if same_visit(worker, history, native, epoch) else rows


async def restore(worker, history, row, origin, account, location, native, epoch):
    source = row["source"]
    turn, item = source["turn"], source["item"]
    if account != worker.conversation.scope["account"] or source["provider"] != history.provider:
        return []
    # A live provider read may already supply an exact finished source. An old
    # app-timeline window has only display text and needs the native reader.
    original = row
    if not row.get("shellLines") or row.get("startByte") or row.get("moreInItem"):
        try:
            async with asyncio.timeout(2):
                original = await native_controls.require(worker.provider, native_controls.ShellSource).shell_source(origin, turn, item)
        except (AgentRuntimeError, TimeoutError, OSError, ValueError):
            return []
        if not original or not same_visit(worker, history, native, epoch):
            return []
    lines = original.get("shellLines", [])
    if lines:
        # Only attest a row which this app had already admitted from that
        # exact provider/account/session. An archive read cannot create a row.
        with history.db:
            history.db.execute(
                """UPDATE messages SET source=json_set(source,'$.shellLines',json(?))
                   WHERE session=(SELECT id FROM sessions WHERE native=? AND account=? AND provider=?)
                   AND turn=? AND item=? AND role='assistant' AND kind=? AND body=?
                   AND json_extract(source,'$.shellLines') IS NULL""",
                (
                    json.dumps(lines),
                    origin,
                    account,
                    source["provider"],
                    turn,
                    item,
                    source["itemKind"],
                    original["visibleText"],
                ),
            )
    return offers(history, epoch, turn, item, location, origin, account)


def confirm(worker, request):
    history = worker.conversation.history
    if history and same_visit(worker, history, request.get("thread"), request.get("epoch")):
        for offer in offers(
            history, worker.editor.epoch, request["work_id"], request["target_id"], checkout(worker)
        ):
            if offer["id"] == request.get("digest"):
                return {"state": "ready", "shell_block": offer}
    return {"state": "changed"}
