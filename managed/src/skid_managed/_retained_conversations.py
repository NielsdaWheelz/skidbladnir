"""Metadata-only discovery of conversations in one enrolled native account."""

from __future__ import annotations

import argparse
import asyncio
import base64
import hashlib
import json
import os
import subprocess
import sys
import unicodedata
from bisect import bisect_right
from collections.abc import Callable
from datetime import UTC, datetime
from itertools import batched, product
from pathlib import Path
from typing import Any
from uuid import UUID

from ._archive_codec import object_value, string
from ._codex_archive import conversation
from ._codex_worker_controls import thread_membership
from ._worker_qualification import CODEX_ACCOUNT_OPERATIONS, load_qualification
from .archive import ArchiveError, ArchiveHome, archive_read
from .codex_app_server import (
    CODEX_THREAD_SOURCES,
    CodexAppServerClient,
    CodexAppServerConfig,
    CodexAppServerResponseError,
    CodexStdioEndpoint,
)
from .errors import AgentRuntimeDefect, AgentRuntimeError

_PAGE_SIZE = 60
_MAX_PAGES_PER_MEMBERSHIP = 20
_PIN_SECTION = "01984de2-8f74-7c91-a3b2-5c5e937cf318"
# The pinned keyboard picker's user-resumable sources, including managed app-server starts.
_RESUME_SOURCES = ["cli", "vscode", "exec", "appServer"]


def scope(provider: str, home: Path) -> str:
    canonical = home.resolve(strict=True)
    if not home.is_absolute() or not canonical.is_dir():
        raise ArchiveError("unavailable")
    return hashlib.sha256(f"{provider}\0{canonical}".encode()).hexdigest()


def uuid(value: object) -> bool:
    try:
        return isinstance(value, str) and str(UUID(value)) == value
    except ValueError:
        return False


def _display(value: object) -> str:
    if not isinstance(value, str):
        return ""
    return " ".join(
        "".join(
            c if unicodedata.category(c) not in {"Cc", "Cf", "Cs"} else " " for c in value
        ).split()
    )[:120]


def _codex_project(cwd: str) -> str:
    # The native local overview groups linked checkouts by their shared Git
    # directory and checkout-relative cwd. Show just that heading's tail.
    try:
        result = subprocess.run(
            [
                "git",
                "-C",
                cwd,
                "rev-parse",
                "--path-format=absolute",
                "--git-dir",
                "--git-common-dir",
                "--show-prefix",
            ],
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            timeout=0.25,
            text=True,
            check=True,
        )
        git_dir, common, prefix = result.stdout.splitlines()
        common_dir = Path(common)
        if Path(git_dir) != common_dir:
            git_entry = Path(git_dir, "gitdir").read_text().strip()
            if Path(git_dir).parent != common_dir / "worktrees" or (
                Path(git_entry).parent.resolve() / prefix != Path(cwd).resolve()
            ):
                return _display(Path(cwd).name)
        if common_dir.name == ".git" and not common_dir.is_symlink():
            return _display(" · ".join((common_dir.parent.name, *Path(prefix).parts)))
    except (OSError, subprocess.SubprocessError, ValueError):
        pass
    return _display(Path(cwd).name)


def _row(
    provider: str,
    account: str,
    thread: str,
    cwd: str,
    name: object,
    updated: datetime,
    *,
    archived: bool = False,
) -> dict[str, Any]:
    return {
        "conversation": {"provider": provider, "account": account, "thread": thread},
        "cwd": cwd,
        "name": _display(name),
        "project": _display(Path(cwd).name),
        "archived": archived,
        "updatedAt": updated.isoformat(),
    }


async def codex_rows(
    client: CodexAppServerClient,
    account: str,
    cwd: str,
    query: str,
    thread: str,
    grants: frozenset[str] = frozenset(),
    *,
    included_threads: set[str] | None = None,
    task_reference: bool = False,
    accept: Callable[[str, bool], bool] | None = None,
    app_pins: set[str] | None = None,
    app_titles: dict[str, str] | None = None,
    fallback_titles: dict[str, str] | None = None,
    collect: Callable[[dict[str, Any]], None] | None = None,
) -> dict[str, Any]:
    rows: list[dict[str, Any]] = []
    seen: set[str] = set()
    pin_order: dict[str, int] = {}
    truncated = False
    query = query.lower()
    included = [thread] if thread else sorted(included_threads) if included_threads else None
    memberships = ("active",) if collect or thread or included_threads is not None else ("pinned", "active")
    # The dashboard separately queries the native interactive group (including
    # local Atlas/ChatGPT roots) and the two resumable non-interactive sources.
    queries: list[tuple[str, list[str]]] = list(product(memberships, ([], ["exec", "appServer"])))
    if not task_reference:
        queries.append(("archived", _RESUME_SOURCES))
    if app_pins and included is None:
        # Native updated-at pagination can omit an old app pin. Verify these ids
        # in bounded native batches before cutting the combined picker page.
        batches = list(batched(sorted(app_pins), _PAGE_SIZE))
    else:
        batches = []
    lookups: list[tuple[str, list[str], list[str] | None]] = [
        ("app-pinned", sources, list(batch))
        for batch, sources in product(batches, ([], ["exec", "appServer"]))
    ]
    lookups.extend((membership, sources, included) for membership, sources in queries)
    for membership, sources, ids in lookups:
        archived = membership == "archived"
        pins = membership == "pinned"
        cursor: str | None = None
        cursors: set[str] = set()
        count = 0
        while True:
            params = {
                "archived": archived,
                "currentAccountOnly": True,
                "modelProviders": [],
                "sourceKinds": sources,
                "sortKey": "section_position" if pins else "updated_at",
                **({"sectionId": _PIN_SECTION, "useStateDbOnly": True} if pins else {}),
                "limit": 1 if thread else _PAGE_SIZE + 1,
                **({"cursor": cursor} if cursor else {}),
                **({"cwd": cwd} if cwd else {}),
                **({"includedThreadIds": ids} if ids is not None else {}),
            }
            try:
                page = object_value(await client.request("thread/list", params))
            except CodexAppServerResponseError as error:
                if pins and error.code in (-32600, -32601, -32602):
                    grants = frozenset()
                    break
                raise ArchiveError("unavailable") from None
            data, state = page.get("data"), page.get("readStates")
            if not isinstance(data, list) or len(data) > (1 if thread else _PAGE_SIZE + 1):
                raise ArchiveError("unsupported")
            states = object_value(state) if state is not None else {}
            for native in data:
                native = object_value(native)
                item, _ = conversation(native, archived=archived)
                path = item.working_directory
                if (
                    item.internal
                    or item.relation == "child"
                    or native.get("ephemeral") is True
                    or task_reference
                    and native.get("threadSource") == "ambient_suggestions"
                ):
                    continue
                if not uuid(item.native_id) or path is None or not Path(path).is_absolute():
                    continue
                if accept and not accept(item.native_id, archived):
                    continue
                if (
                    membership in ("active", "pinned")
                    and app_pins
                    and item.native_id in app_pins
                    and item.native_id in seen
                ):
                    continue
                if membership == "active" and item.native_id in pin_order:
                    continue
                if (
                    item.native_id in seen
                    or (thread and item.native_id != thread)
                    or (included_threads is not None and item.native_id not in included_threads)
                    or (cwd and cwd != path)
                ):
                    raise ArchiveError("source_conflict")
                if query:
                    git = native.get("gitInfo") or {}
                    searchable = (
                        (app_titles or {}).get(item.native_id)
                        or native.get("name")
                        or (fallback_titles or {}).get(item.native_id),
                        native.get("preview"),
                        path,
                        item.native_id,
                        object_value(git).get("branch"),
                    )
                    if not any(
                        isinstance(value, str) and query in value.lower() for value in searchable
                    ):
                        continue
                seen.add(item.native_id)
                if pins:
                    if (
                        not isinstance(section := native.get("section"), dict)
                        or section.get("id") != _PIN_SECTION
                    ):
                        raise ArchiveError("source_conflict")
                    pin_order[item.native_id] = len(pin_order)
                row = _row(
                    "Codex",
                    account,
                    item.native_id,
                    path,
                    native.get("name"),
                    item.updated_at,
                    archived=archived,
                )
                row["createdAt"] = item.created_at.isoformat()
                if "section" in native:
                    section = native["section"]
                    row["pinned"] = (
                        section is not None and object_value(section).get("id") == _PIN_SECTION
                    )
                    operation = "thread.unpin" if row["pinned"] else "thread.pin"
                    if not archived and operation in grants:
                        row["pinOperation"] = operation
                if (
                    archived
                    and object_value(native.get("status")).get("type") == "notLoaded"
                    and "thread.delete_archived" in grants
                ):
                    row["deleteArchived"] = True
                read = states.get(item.native_id)
                if read is not None and "firstUnread" in (position := object_value(read)):
                    row["read"] = position["firstUnread"] is None
                    if isinstance(revision := position.get("revision"), str) and revision:
                        row["readRevision"] = revision
                if collect:
                    collect(row)
                else:
                    rows.append(row)
                count += 1
            cursor = string(page.get("nextCursor"), optional=True)
            if cursor is None:
                break
            if thread or cursor in cursors:
                raise ArchiveError("source_conflict")
            if not collect and (count >= _PAGE_SIZE + 1 or len(cursors) + 1 >= _MAX_PAGES_PER_MEMBERSHIP):
                truncated = True
                break
            cursors.add(cursor)
    if collect:
        return {"conversations": [], "truncated": False}
    rows.sort(key=lambda row: (row["updatedAt"], row["conversation"]["thread"]), reverse=True)
    if pin_order:
        rows.sort(key=lambda row: pin_order.get(row["conversation"]["thread"], len(pin_order)))
    if app_pins:
        rows.sort(key=lambda r: r["conversation"]["thread"] not in app_pins)
    truncated = truncated or len(rows) > _PAGE_SIZE
    if not app_pins:
        rows = rows[:_PAGE_SIZE]
    if not thread and included_threads is None:
        headings: dict[str, str] = {}
        for row in rows:
            path = row["cwd"]
            if path not in headings:
                headings[path] = await asyncio.to_thread(_codex_project, path)
            row["project"] = headings[path]
    return {"conversations": rows, "truncated": truncated}


async def codex_account_action(
    client: CodexAppServerClient,
    account: str,
    cwd: str,
    thread: str,
    operation: str,
    revision: str,
    dispatch: bool,
    permits: Callable[[str], bool],
    *,
    confirmed: bool = False,
) -> dict[str, str]:
    """Act on one exact, account-visible saved root."""
    if (
        operation not in CODEX_ACCOUNT_OPERATIONS
        or not uuid(thread)
        or not Path(cwd).is_absolute()
        or (operation == "thread.read") != bool(revision)
        or (operation == "thread.delete_archived") != confirmed
        or not permits(operation)
    ):
        return {"state": "refused"}

    def check() -> None:
        if not permits(operation):
            raise PermissionError

    if operation == "thread.delete_archived":
        return await _delete_archived(client, cwd, thread, dispatch, check)

    async def current() -> dict[str, Any]:
        rows = (await codex_rows(client, account, cwd, "", thread))["conversations"]
        return rows[0] if len(rows) == 1 else {}

    row = await current()
    if operation == "thread.read":
        if "readRevision" not in row:
            return {"state": "refused"}
        if row["read"]:
            return {"state": "observed", "nativeId": row["readRevision"]}
        if row["readRevision"] != revision:
            return {"state": "conflict"}
        method = "thread/readState/update"
        params = {"threadId": thread, "expectedRevision": revision, "operation": {"type": "read"}}
    else:
        desired = operation == "thread.pin"
        if row.get("archived", True) or "pinned" not in row:
            return {"state": "refused"}
        if row["pinned"] == desired:
            return {"state": "observed", "nativeId": thread}
        method = "thread/section/move"
        params = {"threadId": thread, "sectionId": _PIN_SECTION if desired else None}
    if not dispatch:
        return {"state": "unknown"}

    try:
        reply = object_value(await client.request(method, params, on_write=check))
    except PermissionError:
        return {"state": "refused"}
    except CodexAppServerResponseError as error:
        if isinstance(error.data, dict) and error.data.get("reason") == "readStateConflict":
            return {"state": "conflict"}
        raise
    if operation == "thread.read":
        state = object_value(reply.get("readState"))
        if (
            state.get("firstUnread", True) is None
            and isinstance(after := state.get("revision"), str)
            and after
        ):
            return {"state": "applied", "nativeId": after}
    elif not reply and (await current()).get("pinned") is (operation == "thread.pin"):
        return {"state": "applied", "nativeId": thread}
    return {"state": "unknown"}


async def _delete_archived(
    client: CodexAppServerClient,
    cwd: str,
    thread: str,
    dispatch: bool,
    check: Callable[[], None],
) -> dict[str, str]:
    async def absent() -> bool:
        # Unscoped membership distinguishes deletion from account invisibility.
        for archived in (False, True):
            if (
                await thread_membership(
                    client, thread, archived=archived, sources=CODEX_THREAD_SOURCES
                )
                is not None
            ):
                return False
        try:
            await client.request("thread/read", {"threadId": thread, "includeTurns": False})
        except CodexAppServerResponseError as error:
            if error.code == -32600 and error.detail == f"thread not loaded: {thread}":
                return True
            raise
        return False

    if not dispatch:
        if await absent():
            return {"state": "observed", "nativeId": thread}
        return {"state": "unknown"}

    # An exact UUID can belong to a managed app-server or CLI history.
    row = await thread_membership(
        client, thread, archived=True, current_account=True, sources=tuple(_RESUME_SOURCES)
    )
    if (
        row is None
        or row.get("cwd") != cwd
        or row.get("ephemeral") is True
        or object_value(row.get("status")).get("type") != "notLoaded"
    ):
        return {"state": "refused"}
    item, _ = conversation(row, archived=True)
    if (
        item.internal
        or item.relation == "child"
        or (
            await thread_membership(client, thread, archived=False, sources=CODEX_THREAD_SOURCES)
            is not None
        )
    ):
        return {"state": "refused"}
    try:
        reply = await client.request("thread/delete", {"threadId": thread}, on_write=check)
    except CodexAppServerResponseError as error:
        if error.is_referenced_delete(thread):
            return {"state": "refused"}
        raise
    except PermissionError:
        return {"state": "refused"}
    if reply == {} and await absent():
        return {"state": "applied", "nativeId": thread}
    return {"state": "unknown"}


def claude_rows(
    home: Path,
    account: str,
    cwd: str,
    query: str,
    thread: str,
    *,
    included_threads: set[str] | None = None,
    accept: Callable[[str, bool], bool] | None = None,
    app_pins: set[str] | None = None,
    app_titles: dict[str, str] | None = None,
    collect: Callable[[dict[str, Any]], None] | None = None,
) -> dict[str, Any]:
    from ._claude_history import saved_workspace
    from .claude_sdk import ClaudeSdkAdapter

    sdk = ClaudeSdkAdapter._load_sdk()

    # This code runs in a process whose native config is already account-bound.
    # Exact lookup checks for a duplicate id before SDK worktree fallback can
    # select an arbitrary copy. An explicit cwd must match the native record.
    projects = home / "projects"
    journals: dict[str, list[Path]] = {}
    if collect:
        # glob and the SDK can silently skip inaccessible project directories.
        try:
            folders = list(projects.iterdir())
        except FileNotFoundError:
            folders = []
        for folder in folders:
            if folder.is_dir():
                for journal in folder.iterdir():
                    if journal.suffix == ".jsonl" and uuid(journal.stem):
                        if journal.stem in journals:
                            raise ArchiveError("source_conflict")
                        with journal.open("rb"):
                            pass
                        journals[journal.stem] = [journal]
    else:
        for journal in projects.glob(f"*/{thread or '*'}.jsonl"):
            journals.setdefault(journal.stem, []).append(journal)
    if thread:
        if len(journals.get(thread, ())) > 1:
            raise ArchiveError("source_conflict")
        if thread not in journals:
            return {"conversations": [], "truncated": False}
        item = sdk.get_session_info(thread)
        items = [item] if item is not None else []
    else:
        items = sdk.list_sessions()
    marker = home / ".provider-runtime" / "archive-internal"
    rows = []
    if app_pins:
        items = sorted(items, key=lambda item: item.session_id not in app_pins)
    for item in items:
        if not uuid(item.session_id) or (marker / item.session_id).is_file():
            continue
        if included_threads is not None and item.session_id not in included_threads:
            continue
        if accept and not accept(item.session_id, False):
            continue
        name = (app_titles or {}).get(item.session_id) or _display(item.custom_title)
        if query and not collect and query.casefold() not in name.casefold():
            continue
        matching = journals.get(item.session_id, [])
        if len(matching) != 1:
            if collect:
                raise ArchiveError("source_conflict")
            continue
        try:
            current = saved_workspace(matching[0], item.session_id, item.cwd)
        except FileNotFoundError:
            if collect:
                raise ArchiveError("source_conflict") from None
            continue  # Native relocation crossed this metadata read.
        if not current or (cwd and current != cwd):
            continue
        if collect and query and not any(
            query.casefold() in (value or "").casefold()
            for value in (name, item.summary, current, item.session_id, item.git_branch, item.tag)
        ):
            continue
        updated = datetime.fromtimestamp(item.last_modified / 1000, UTC)
        row = _row("Claude", account, item.session_id, current, name, updated)
        created = item.created_at
        if created is None:
            # Older journals may lack a timestamp in their first record.
            created = getattr(matching[0].stat(), "st_birthtime", 0) * 1000
        row["createdAt"] = datetime.fromtimestamp(created / 1000, UTC).isoformat()
        if tag := _display(item.tag):
            row["tag"] = tag
        if collect:
            collect(row)
            continue
        rows.append(row)
        if len(rows) > _PAGE_SIZE and (not app_pins or item.session_id not in app_pins):
            break
    return {
        "conversations": rows if app_pins else rows[:_PAGE_SIZE],
        "truncated": len(rows) > _PAGE_SIZE,
    }


async def native_absent(
    executable: Path, provider: str, home: Path, account: str, native: str
) -> bool:
    """Check the exact address across the selected account, including archived conversations."""
    if scope(provider.title(), home) != account or not uuid(native):
        raise ArchiveError("source_conflict")
    if provider == "claude":
        # An unreadable, moved or partial journal must never authorize a replacement.
        return not any((home / "projects").glob(f"*/{native}.jsonl"))
    env = {
        k: os.environ[k]
        for k in ("HOME", "PATH", "USER", "LOGNAME", "LANG", "LC_ALL", "TMPDIR")
        if k in os.environ
    }
    env["CODEX_HOME"] = str(home)
    async with CodexAppServerClient(
        CodexAppServerConfig(
            endpoint=CodexStdioEndpoint(executable, env),
            request_policy="observe_only",
            experimental_api=True,
        )
    ) as client:
        page = await codex_rows(client, account, "", "", native)
    return not page["truncated"] and not page["conversations"]


async def _reference_page(
    home: ArchiveHome,
    native: str,
    cursor: str,
    page: dict[str, Any],
    results: Path,
    binding: dict[str, Any] | None,
    *,
    preview: bool = False,
) -> dict[str, Any]:
    rows = page["conversations"]
    if len(rows) != 1 or (rows[0]["archived"] and not preview) or rows[0]["conversation"]["thread"] != native:
        raise ArchiveError("source_conflict")
    if binding is not None:
        from ._app_history import reference_page

        return reference_page(results, binding, cursor)
    after = checkpoint = None
    offset, digest = 0, ""
    if cursor:
        marker, digest, offset = json.loads(
            base64.urlsafe_b64decode(cursor + "=" * (-len(cursor) % 4))
        )
        if (
            not isinstance(marker, str)
            or not marker
            or not isinstance(digest, str)
            or type(offset) is not int
            or offset < 0
        ):
            raise ArchiveError("unsupported")
        if offset:
            checkpoint = marker
        else:
            after = marker
    history = await archive_read(home, native, after, checkpoint)
    if checkpoint and (
        not history.events
        or history.events[0].native_digest != digest
        or history.events[0].native_event_id != checkpoint
    ):
        raise ArchiveError("history_changed")
    output = []
    left = 20000

    def continuation(marker: str, digest: str = "", at: int = 0) -> str:
        data = json.dumps([marker, digest, at], separators=(",", ":")).encode()
        return base64.urlsafe_b64encode(data).decode().rstrip("=")

    following = continuation(history.next) if history.next else ""
    for event in history.events:
        if event.kind != "text" or event.role not in ("owner", "assistant") or not event.text:
            continue
        if offset > len(event.text):
            raise ArchiveError("history_changed")
        text = event.text[offset : offset + left]
        output.append(
            {
                "id": event.native_event_id,
                "role": "user" if event.role == "owner" else "assistant",
                "text": text,
            }
        )
        if offset + len(text) < len(event.text):
            following = continuation(event.native_event_id, event.native_digest, offset + len(text))
            break
        left -= len(text)
        offset = 0
        if left == 0 and event != history.events[-1]:
            following = continuation(event.native_event_id)
            break
    return {"messages": output, "next": following, "caughtUp": history.caught_up and not following}


async def _read(options: argparse.Namespace) -> dict[str, Any]:
    provider = options.provider.title()
    home = options.account_home
    account = scope(provider, home)
    if account != options.expected_account:
        raise ArchiveError("source_conflict")
    if options.thread and not uuid(options.thread):
        raise ArchiveError("unsupported")
    query, thread = options.query.strip(), options.thread
    if not thread and uuid(query):
        query, thread = "", query
    from . import _app_lifecycle, _thread_order
    from ._app_history import AppHistory, _path
    from ._conversations import _records, find_conversation

    retired: set[tuple[str, str, str]] = set()
    records = _records(options.results, options.environment, retired)
    states = {}
    fallback_titles = {}
    for record in records:
        if (
            record["provider"] != provider.lower()
            or record["account"] != account
            or options.cwd
            and record["cwd"] != options.cwd
        ):
            continue
        if thread and thread not in (record["native"], record["thread"]):
            continue
        native = record["native"]
        if title := record.get("initialTitle"):
            fallback_titles[native] = title
        if native not in states:
            states[native] = _app_lifecycle.read(options.results, record)

    present_natives: set[str] = set()
    live = set(options.live_thread)

    def accepts(native: str, archived: bool) -> bool:
        if options.closed_only:
            if native in live or (provider.lower(), account, native) in retired:
                return False
        if states.get(native, {}).get("state") == "deleted":
            return False
        state = "archived" if archived else states.get(native, {}).get("state", "active")
        if options.shelf == "recent":
            return state in ("active", "settled")
        return not options.shelf or options.shelf == state

    def accepts_native(native: str, archived: bool) -> bool:
        if options.closed_only and native in states:
            present_natives.add(native)
        return accepts(native, archived)

    app_pins = {
        native
        for native, state in states.items()
        if (state.get("pinnedAt") or options.shelf == "active") and accepts(native, False)
    }

    def binding(ident: str, *, native: bool = False) -> dict[str, Any] | None:
        return find_conversation(
            options.results,
            options.environment,
            ident,
            provider=provider,
            account=account,
            cwd=options.cwd or None,
            by_native=native,
            include_closed=True,
            snapshot=(records, retired),
        )

    selected = (binding(thread) or binding(thread, native=True)) if thread else None
    preview = options.page_kind == "saved"
    if preview:
        if not thread or not options.cwd:
            raise ArchiveError("source_conflict")
        if selected:
            if selected["thread"] != thread:
                # A native selection has since become part of an app conversation.
                raise ArchiveError("source_conflict")
            from ._app_history import reference_page
            from ._conversations import _current_row

            visits = [r for r in records if r["thread"] == thread]
            current = _current_row(options.results, options.environment, thread, visits, True)
            if current != selected or states[selected["native"]].get("state") == "deleted":
                raise ArchiveError("source_conflict")
            return {
                **reference_page(
                    options.results, current, options.after, options.item, with_activity=True,
                    link_index=options.link_index,
                ),
                "thread": {"environmentId": options.environment, "threadId": thread},
            }
    if options.item or options.link_index is not None:
        raise ArchiveError("unsupported")
    if selected:
        if selected.get("closedReason"):
            if not options.operation and not options.page_kind:
                return {"conversations": [], "truncated": False}
            raise ArchiveError("unavailable")
        thread = selected["native"]

    def bind_row(row: dict[str, Any]) -> bool:
        identity = row["conversation"]
        if identity["thread"] in states and (known := binding(identity["thread"], native=True)):
            if known.get("closedReason"):
                return False
            if known["cwd"] != row["cwd"]:
                raise ArchiveError("source_conflict")
            identity["thread"] = known["thread"]
            row["lifecycle"] = states[known["native"]]
            if created := known.get("created"):
                row["createdAt"] = datetime.fromtimestamp(created, UTC).isoformat()

            if title := row["lifecycle"].get("title"):
                row["name"] = title
            elif not row.get("name"):
                row["name"] = known["title"]
        return True

    # Keep at most a public page and its lookahead, even when a sparse filter
    # must read through many native pages. Compare instants, including ties
    # across native sources and app-only visits after identity projection.
    def key(updated: str, ident: str):
        return datetime.max.replace(tzinfo=UTC) - datetime.fromisoformat(updated), ident

    after = key(options.after_activity, options.after_thread) if options.after_thread else None
    ranked: list[tuple[Any, str]] = []
    winners: list[dict[str, Any]] = []

    def offer(row: dict[str, Any]) -> None:
        ident = row["conversation"]["thread"]
        timestamp = row["updatedAt"]
        if options.shelf == "settled":
            lifecycle = row.get("lifecycle") or {}
            if lifecycle.get("state") != "settled":
                return
            timestamp = lifecycle.get("settledAt") or timestamp
        position = key(timestamp, ident)
        if ident in live or after is not None and position <= after:
            return
        at = bisect_right(ranked, position)
        if at <= _PAGE_SIZE:
            ranked.insert(at, position)
            winners.insert(at, row)
            del ranked[_PAGE_SIZE + 1:]
            del winners[_PAGE_SIZE + 1:]

    def collect(row: dict[str, Any]) -> None:
        if bind_row(row):
            offer(row)

    def project(page: dict[str, Any]) -> dict[str, Any]:
        from ._scratch import registration

        visible = [row for row in page["conversations"] if bind_row(row)]
        # The app retains empty visits other providers discard. Antigravity's
        # picker is entirely app-owned because ACP does not bind a subscriber.
        present = {r["conversation"]["thread"] for r in visible}
        if included is None and not options.operation and not options.page_kind:
            candidates = [selected] if thread else records
            for known in sorted(
                (k for k in candidates if k), key=lambda k: k["updated"], reverse=True
            ):
                app = known["thread"]
                if (
                    app in present
                    or known.get("closedReason")
                    or known["provider"] != provider.lower()
                    or known["account"] != account
                    or options.cwd
                    and known["cwd"] != options.cwd
                    or options.closed_only and (known["native"] in live or known["native"] in present_natives)
                    or query and not any(query.casefold() in text.casefold() for text in (
                        states[known["native"]].get("title") or known["title"], known["cwd"], app,
                    ))
                    or not accepts(known["native"], False)
                    or provider != "Antigravity" and not AppHistory.empty_visit(options.results, known)
                ):
                    continue
                extra = _row(
                    provider,
                    account,
                    app,
                    known["cwd"],
                    states[known["native"]].get("title") or known["title"],
                    datetime.fromtimestamp(known["updated"], UTC),
                )
                created = known.get("created")
                if created is None:
                    # An old, empty app record may have no native journal.
                    created = getattr(_path(options.results, app).stat(), "st_birthtime", 0)
                extra.update(appOnly=True, lifecycle=states[known["native"]],
                             createdAt=datetime.fromtimestamp(created, UTC).isoformat())
                if options.closed_only:
                    offer(extra)
                else:
                    visible.append(extra)
                present.add(app)
        if options.closed_only:
            visible = winners
        for row in visible:
            if row["archived"]:
                row["nativeArchived"] = True
            if lifecycle := row.get("lifecycle"):
                if "read" in lifecycle:
                    row["read"] = lifecycle["read"]
                # Keep a pre-existing native pin and its native unpin action.
                if lifecycle.get("pinnedAt") or not row.get("pinned"):
                    row.pop("pinOperation", None)
                    row["pinned"] = bool(lifecycle.get("pinnedAt"))
                if lifecycle["state"] == "archived":
                    row["archived"] = True
                    row.pop("pinOperation", None)
            if provider != "Antigravity" and not row["archived"] and (
                not row.get("pinned") or row.get("lifecycle", {}).get("pinnedAt")
            ):
                row.setdefault("pinned", False)
                row["pinOperation"] = "app.unpin" if row["pinned"] else "app.pin"
        # Keep the provider's pin order. App-only sessions participate by their app time.
        if not options.closed_only and any(row.get("appOnly") for row in visible):
            pins = [r for r in visible if r.get("pinned")]
            visible = pins + sorted(
                (r for r in visible if not r.get("pinned")),
                key=lambda r: r["updatedAt"],
                reverse=True,
            )
        if not options.closed_only:
            visible.sort(key=lambda r: (r.get("lifecycle") or {}).get("pinnedAt", ""), reverse=True)
        if options.shelf == "active":
            _thread_order.sort_rows(visible)
        headings: dict[str, str] = {}
        for row in visible[:_PAGE_SIZE]:
            if options.closed_only and provider == "Codex" and not row.get("appOnly"):
                path = row["cwd"]
                if path not in headings:
                    headings[path] = _codex_project(path)
                row["project"] = headings[path]
            if marker := registration(options.results, Path(row["cwd"])):
                row["project"] = (
                    json.loads(marker.read_bytes())["title"] if marker.exists() else "No project"
                )
        return {
            "conversations": visible[:_PAGE_SIZE],
            **({"orderPlan": _thread_order.plan(visible[:_PAGE_SIZE], json.loads(options.move), options.results, options.environment)} if options.move else {}),
            "truncated": page["truncated"] or len(visible) > _PAGE_SIZE,
        }

    included = set(json.loads(options.reference_ids)) if options.reference_ids else None
    if included is not None and (
        not included
        or len(included) > _PAGE_SIZE
        or any(not uuid(i) for i in included)
        or thread
        or query
        or options.operation
        or options.page_kind
    ):
        raise ArchiveError("unsupported")
    if options.page_kind and (not options.thread or options.operation or query):
        raise ArchiveError("unsupported")
    if options.after and not options.page_kind:
        raise ArchiveError("unsupported")
    if provider == "Antigravity":
        if options.operation or options.page_kind or options.move:
            raise ArchiveError("unsupported")
        return project({"conversations": [], "truncated": False})
    async def read_history(home: ArchiveHome, page: dict[str, Any]) -> dict[str, Any]:
        result = await _reference_page(home, thread, options.after, page, options.results, selected, preview=preview)
        if preview:
            result.update(source="native", thread={"environmentId": options.environment, "threadId": thread})
        return result

    if provider == "Claude":
        if options.operation:
            raise ArchiveError("unsupported")
        if home.resolve() == (Path.home() / ".claude").resolve():
            os.environ.pop("CLAUDE_CONFIG_DIR", None)
        else:
            os.environ["CLAUDE_CONFIG_DIR"] = str(home)
        page = claude_rows(
            home,
            account,
            options.cwd,
            query,
            thread,
            included_threads=included,
            accept=accepts_native,
            app_pins=app_pins if not options.closed_only and not thread and included is None else None,
            collect=collect if options.closed_only else None,
            app_titles={k:v["title"] for k,v in states.items() if v.get("title")},
        )
        if options.page_kind:
            return await read_history(ArchiveHome("claude", home), page)
        return project(page)
    environment = {
        key: os.environ[key]
        for key in ("HOME", "PATH", "USER", "LOGNAME", "LANG", "LC_ALL", "TMPDIR")
        if key in os.environ
    }
    environment["CODEX_HOME"] = str(home)
    os.environ["CODEX_HOME"] = str(home)
    grants = load_qualification(options.executable, "codex", options) & CODEX_ACCOUNT_OPERATIONS
    if options.operation and options.operation not in grants:
        return {"state": "refused"}
    endpoint = CodexStdioEndpoint(options.executable, environment)
    async with CodexAppServerClient(
        CodexAppServerConfig(
            endpoint=endpoint, request_policy="observe_only", experimental_api=True
        ),
    ) as client:
        if options.operation:
            effect = await codex_account_action(
                client,
                account,
                options.cwd,
                thread,
                options.operation,
                options.revision,
                not options.observe,
                lambda operation: operation in grants and scope(provider, home) == account,
                confirmed=options.confirm,
            )
            if (
                options.operation == "thread.delete_archived"
                and effect.get("state") in {"applied", "observed"}
                and effect.get("nativeId") == thread
            ):
                from ._question_history import QuestionFiles

                QuestionFiles(options.results, account).cut(thread, None)
            return effect
        page = await codex_rows(
            client,
            account,
            options.cwd,
            query,
            thread,
            grants,
            included_threads=included,
            accept=accepts_native,
            app_pins=app_pins if not options.closed_only and not thread and included is None else None,
            collect=collect if options.closed_only else None,
            app_titles={k:v["title"] for k,v in states.items() if v.get("title")},
            fallback_titles=fallback_titles,
        )
        if options.page_kind:
            return await read_history(ArchiveHome("codex", home, endpoint), page)
        return project(page)


def main(arguments: list[str]) -> None:
    parser = argparse.ArgumentParser(description="read retained local conversation metadata")
    parser.add_argument("provider", choices=("codex", "claude", "antigravity"))
    parser.add_argument("--account-home", type=Path, required=True)
    parser.add_argument("--expected-account", required=True)
    parser.add_argument("--executable", type=Path, required=True)
    parser.add_argument("--cwd", default="")
    parser.add_argument("--query", default="")
    parser.add_argument("--thread", default="")
    parser.add_argument("--move", default="")
    parser.add_argument("--closed-only", action="store_true")
    parser.add_argument("--after-activity", default="")
    parser.add_argument("--after-thread", default="")
    parser.add_argument("--live-thread", action="append", default=[])
    parser.add_argument(
        "--shelf", choices=("", "active", "snoozed", "settled", "archived", "recent"), default=""
    )
    parser.add_argument("--results", type=Path, required=True)
    parser.add_argument("--environment", required=True)
    pages = parser.add_mutually_exclusive_group()
    pages.add_argument("--reference-page", dest="page_kind", action="store_const", const="reference")
    pages.add_argument("--saved-page", dest="page_kind", action="store_const", const="saved")
    parser.add_argument("--item", default="")
    parser.add_argument("--link-index", type=int)
    parser.add_argument("--reference-ids", default="")
    parser.add_argument("--after", default="")
    parser.add_argument(
        "--operation",
        choices=sorted(CODEX_ACCOUNT_OPERATIONS - {"worktree.list", "worktree.remove"}),
        default="",
    )
    parser.add_argument("--revision", default="")
    parser.add_argument("--observe", action="store_true")
    parser.add_argument("--confirm", action="store_true")
    options = parser.parse_args(arguments)
    try:
        print(json.dumps(asyncio.run(_read(options)), ensure_ascii=False, separators=(",", ":")))
    except (
        AgentRuntimeError,
        AgentRuntimeDefect,
        CodexAppServerResponseError,
        OSError,
        subprocess.SubprocessError,
        ImportError,
        ValueError,
        OverflowError,
    ):
        print("retained conversations unavailable", file=sys.stderr)
        raise SystemExit(1) from None
