"""Metadata-only discovery of conversations in one enrolled native account."""

from __future__ import annotations

import argparse
import asyncio
import base64
import hashlib
import json
import os
import sqlite3
import subprocess
import sys
import unicodedata
from bisect import bisect_right
from collections.abc import AsyncIterator, Callable
from contextlib import closing
from datetime import UTC, datetime
from functools import cache
from itertools import islice, product
from pathlib import Path
from typing import Any
from uuid import UUID

from wcwidth import iter_graphemes

from ._archive_codec import object_value, string
from ._codex_archive import conversation
from ._codex_catalog import (
    PAGE,
    Occurrence,
    account_observation,
    authorization_lost,
    current_member,
    exact_membership,
    indexed_members,
    membership_pages,
    pages,
)
from ._codex_worker_controls import thread_membership
from ._worker_qualification import CODEX_ACCOUNT_OPERATIONS, load_qualification
from .archive import ArchiveError, ArchiveHome, archive_read
from .codex_app_server import (
    CODEX_RESUME_SOURCES,
    CODEX_THREAD_SOURCES,
    CodexAppServerClient,
    CodexAppServerConfig,
    CodexAppServerResponseError,
    CodexStdioEndpoint,
)
from .errors import AgentRuntimeDefect, AgentRuntimeError

_PAGE_SIZE = 60
_CATALOG_SECONDS = 4.8
_PIN_SECTION = "01984de2-8f74-7c91-a3b2-5c5e937cf318"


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


def _codex_title_part(text: str, limit: int) -> str:
    # Stock Codex truncates before OSC sanitization. Several distinct names
    # may therefore emit exactly the same bytes.
    clusters = list(islice(iter_graphemes(text.strip()), limit + 1))
    if len(clusters) > limit:
        clusters = [*clusters[:limit - 3], "..."]
    chars = []
    for char in "".join(clusters):
        point = ord(char)
        if char.isspace():
            chars.append(" ")
        elif not (unicodedata.category(char) == "Cc" or point in (0xAD, 0x34F, 0x61C, 0x180E, 0xFEFF)
                  or 0x200B <= point <= 0x200F or 0x202A <= point <= 0x202E or 0x2060 <= point <= 0x206F
                  or 0xFE00 <= point <= 0xFE0F or 0xFFF9 <= point <= 0xFFFB or 0x1BCA0 <= point <= 0x1BCA3
                  or 0xE0100 <= point <= 0xE01EF):
            chars.append(char)
    return " ".join("".join(chars).split())


def _title_phase(title: str) -> str:
    prefix = "● " if title.startswith("● ") else ""
    rest = title[len(prefix):]
    word, space, tail = rest.partition(" ")
    if space and word in tuple("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏"):
        return prefix + "⠋ " + tail
    if rest.startswith("[ . ] Action Required | "):
        return prefix + "[ ! ]" + rest[len("[ . ]"):]
    return title


def _codex_session_names(home: Path) -> bytes:
    # Stock 0.174 appends every rename here, including rollouts not yet in the
    # logical thread index. Only the latest entry for an id is current.
    try:
        return (home / "session_index.jsonl").read_bytes()
    except FileNotFoundError:
        return b""


def _codex_index_names(database: Path) -> dict[str, str]:
    # Candidate ids only. The native server owns account eligibility, archive
    # status and exact thread reads. Never open a transcript or create a DB.
    with closing(sqlite3.connect(database.as_uri() + "?mode=ro", uri=True, timeout=0.15)) as db:
        return dict(db.execute("SELECT id, name FROM threads WHERE name IS NOT NULL AND name != ''"))


async def _codex_title_rows(
    client: CodexAppServerClient, candidates: set[str], indexed_names: dict[str, str] | None,
) -> AsyncIterator[tuple[dict, bool]]:
    params = {"currentAccountOnly": True, "modelProviders": [], "sourceKinds": list(CODEX_THREAD_SOURCES),
              "limit": PAGE, "sortKey": "created_at"}
    # Names and UUIDs absent from the database can refer to unindexed rollouts.
    # Prove membership in the physical catalog before counting them. An indexed
    # id omitted from both exact account-scoped queries is outside this account.
    pending = candidates.difference(indexed_names or ())
    for archived in (False, True):
        request = {**params, "archived": archived, "useStateDbOnly": True}
        if indexed_names is None:
            async for rows, _ in pages(client, request):
                for row in rows:
                    row = object_value(row)
                    pending.discard(row.get("id"))
                    yield row, archived
        else:
            for occurrence in (await indexed_members(client, request, candidates)).values():
                if not occurrence.row:
                    raise ArchiveError("source_conflict")
                pending.discard(occurrence.row.get("id"))
                yield occurrence.row, archived

    if pending:
        for archived in (False, True):
            found: dict[str, Occurrence] = {}
            async for _ in membership_pages(client, {**params, "archived": archived}, found, pending):
                pass
            for ident, occurrence in found.items():
                if not occurrence.row or occurrence.row.get("id") != ident:
                    raise ArchiveError("source_conflict")
                yield occurrence.row, archived


async def _codex_title_thread(client: CodexAppServerClient, title: str, observed_cwd: Path, home: Path) -> dict[str, str]:
    # The foreground may use a project-only or custom title. A similarly
    # named thread elsewhere in its account cannot supply the missing name.
    if len(title) >= 240:
        return {"reason": "title_unsupported"}  # the whole OSC may already have been cut mid-grapheme
    account = await account_observation(client)
    config = object_value(await client.request("config/read", {"cwd": str(observed_cwd), "includeLayers": True}))
    tui = object_value(object_value(config.get("config")).get("tui") or {})
    template = tui.get("terminal_title")
    if template is None:
        template = ["activity", "thread-name", "project-name"]
    if not isinstance(template, list) or not all(isinstance(item, str) for item in template):
        raise ArchiveError("source_conflict")
    activity = template[:1] in (["activity"], ["spinner"])
    items = template[1:] if activity else template
    if not items or items[0] not in ("thread-name", "thread-title", "thread") or items[1:] not in ([], ["project-name"], ["project"]):
        return {"reason": "title_unsupported"}
    labels = {title}  # a literal indicator is a possible part of the actual thread name
    if activity:
        stripped = title.removeprefix("● ")
        labels.add(stripped.removeprefix("⠋ ").removeprefix("[ ! ] Action Required | "))
    projects: dict[Path, str] = {}

    async def project(cwd: Path) -> str:
        if cwd not in projects:
            base = cwd if cwd.is_dir() else cwd.parent
            root = next((p for p in (base, *base.parents) if (g := p / ".git").exists()
                         and (not g.is_dir() or (g / "HEAD").exists())), None)
            if root is None:
                layers = (config if cwd == observed_cwd else object_value(await client.request(
                    "config/read", {"cwd": str(cwd), "includeLayers": True}
                ))).get("layers")
                if not isinstance(layers, list):
                    raise ArchiveError("source_conflict")
                # The API sends high-to-low layers; the TUI picks low-to-high.
                root = cwd
                for layer in reversed(layers):
                    source = object_value(object_value(layer).get("name"))
                    if source.get("type") == "project":
                        folder = Path(string(source.get("dotCodexFolder")))
                        if not folder.is_absolute():
                            raise ArchiveError("source_conflict")
                        root = folder.parent
                        break
            projects[cwd] = _codex_title_part(root.name or str(root), 24)
        return projects[cwd]

    if items[1:] and await project(observed_cwd) in labels:
        return {"reason": "title_missing"}

    @cache
    def possible(name: str | None, ident: str) -> str:
        label = _title_phase(_codex_title_part(name or (ident if items[0] != "thread-name" else ""), 48))
        return label if label and any(value == label or value.startswith(label + " | ") for value in labels) else ""

    journal = _codex_session_names(home)
    names: dict[str, str] = {}
    for line in journal.splitlines():
        entry = object_value(json.loads(line))
        ident, name = entry.get("id"), entry.get("thread_name")
        if not uuid(ident) or not isinstance(name, str):
            raise ArchiveError("source_conflict")
        names[ident] = name

    # Read two small name indexes, then request only candidate ids. Full-size
    # thread/list rows carry previews and cost seconds per pane in large homes.
    store = object_value(object_value(await client.request("config/read", {})).get("config"))
    db_home = Path(string(store["sqlite_home"])) if store.get("sqlite_home") is not None else home
    database = db_home / "state_5.sqlite"
    if not db_home.is_absolute():
        raise ArchiveError("source_conflict")
    indexed_names = None
    if database.is_file() and (store.get("thread_store") or {"type": "local"}) == {"type": "local"}:
        try:
            indexed_names = _codex_index_names(database)
        except sqlite3.Error:
            pass  # Missing/incompatible index uses complete native pagination.
    candidates = {ident for ident, name in names.items() if possible(name, ident)}
    if items[0] != "thread-name":
        candidates.update(ident for value in labels if uuid(ident := value.partition(" | ")[0]))
    if indexed_names is not None:
        candidates.update(ident for ident, name in indexed_names.items() if possible(name, ident))

    matches: list[tuple[dict, str]] = []
    seen: set[str] = set()

    async for row, archived in _codex_title_rows(client, candidates, indexed_names):
        ident, name = row.get("id"), row.get("name")
        if not uuid(ident) or ident in seen or name is not None and not isinstance(name, str):
            raise ArchiveError("source_conflict")
        seen.add(ident)
        label = possible(name or names.get(ident), ident)
        if name and ident in names and name != names[ident] and (label or possible(names[ident], ident)):
            raise ArchiveError("source_conflict")
        if not label:
            continue
        cwd = Path(string(row.get("cwd")))
        if not cwd.is_absolute():
            raise ArchiveError("source_conflict")
        full = f"{label} | {await project(cwd)}" if items[1:] else label
        if full in labels or label in labels:
            # A literal name can veto an indistinguishable composite, but
            # only the configured title shape can establish a destination.
            reason = "conversation_archived" if archived else ""
            matches.append((row, reason if full in labels else "title_not_found"))

    result = {"reason": "title_not_found"}
    if len(matches) > 1:
        result = {"reason": "title_not_unique"}
    elif matches:
        row, reason = matches[0]
        if reason:
            result = {"reason": reason}
        else:
            # Confirm the one proposed destination without hydrating turns or
            # opening a writer. A stale logical row can outlive its rollout.
            response = object_value(await client.request("thread/read", {"threadId": row["id"], "includeTurns": False}))
            current = object_value(response.get("thread"))
            if any(current.get(key) != row.get(key) for key in ("id", "name", "cwd", "path")):
                raise ArchiveError("source_conflict")
            result = {"native": row["id"]}
    if indexed_names is not None and indexed_names != _codex_index_names(database):
        raise ArchiveError("source_conflict")
    if await account_observation(client) != account or journal != _codex_session_names(home):
        raise ArchiveError("source_conflict")
    return result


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
    deadline: float | None = None,
    omitted: set[str] | None = None,
    observed: set[str] | None = None,
    defer_cut: bool = False,
    with_pins: bool = True,
) -> dict[str, Any]:
    rows: list[dict[str, Any]] = []
    query = query.lower()
    wanted = {thread} if thread else included_threads
    reasons: set[str] = set()
    omitted = omitted if omitted is not None else set()
    memberships = ("pinned", "active") if with_pins and wanted is None else ("active",)
    lookups = list(product(memberships, ([], ["exec", "appServer"])))
    if not task_reference:
        lookups.append(("archived", list(CODEX_RESUME_SOURCES)))
    observations: list[tuple[str, dict[str, Occurrence]]] = []
    pin_order: dict[str, int] = {}
    readable = False

    async def discover() -> None:
        scans: list[tuple[dict, dict[str, Occurrence]]] = []
        for membership, sources in lookups:
            pins = membership == "pinned"
            params = {
                "archived": membership == "archived", "currentAccountOnly": True,
                "modelProviders": [], "sourceKinds": sources, "limit": PAGE,
                "sortKey": "section_position" if pins else "updated_at",
                **({"sectionId": _PIN_SECTION, "useStateDbOnly": True} if pins else {}),
            }
            found = await indexed_members(client, params, wanted, query) if wanted is not None else {}
            observations.append((membership, found))
            scans.append((params, found))
        missing = None
        if wanted is not None:
            # The qualified logical index assigns a current thread to its scope.
            # Inspect complementary scopes before using it, then discover legacy misses.
            missing = wanted.difference(ident for _, found in scans for ident in found)
        async def scan(params: dict, found: dict[str, Occurrence]) -> None:
            nonlocal grants, readable
            pending = None if missing is None else missing | {
                ident for ident, occurrence in found.items() if occurrence.duplicate_index
            }
            if pending is not None and not pending:
                return
            try:
                physical = {} if wanted is not None else found
                async for _ in membership_pages(client, params, physical, pending, query):
                    readable = True
                if physical is not found:
                    found.update(physical)
            except CodexAppServerResponseError as error:
                unsupported_pin = params.get("sectionId") and error.code in (-32600, -32601, -32602)
                if unsupported_pin and not found and not authorization_lost(error):
                    grants = frozenset()
                    return
                if wanted is None and error.code == -32603 and not authorization_lost(error):
                    # A native storage failure in this membership does not erase siblings.
                    reasons.add("catalog_read_incomplete")
                    return
                raise

        # Sparse source filters may take several seconds inside the native server.
        # Independent memberships use one connection and one monotonic deadline.
        tasks = [asyncio.create_task(scan(params, found)) for params, found in scans]
        try:
            await asyncio.gather(*tasks)
        finally:
            for task in tasks:
                task.cancel()
            await asyncio.gather(*tasks, return_exceptions=True)

    def project(native: dict, archived: bool, occurrence: Occurrence) -> dict | None:
        item, _ = conversation(native, archived=archived)
        path = item.working_directory
        if (
            item.internal
            or item.relation == "child"
            or native.get("ephemeral") is True
            or task_reference
            and native.get("threadSource") == "ambient_suggestions"
        ):
            return None
        if not uuid(item.native_id) or path is None or not Path(path).is_absolute() or (cwd and cwd != path):
            return None
        if accept and not accept(item.native_id, archived):
            return None
        if query:
            git = native.get("gitInfo") or {}
            searchable = (
                (app_titles or {}).get(item.native_id) or native.get("name") or (fallback_titles or {}).get(item.native_id),
                native.get("preview"),
                path,
                item.native_id,
                object_value(git).get("branch"),
            )
            if not native.get("previewMatches") and not any(
                isinstance(value, str) and query in value.lower() for value in searchable
            ):
                return None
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
            and "thread.delete_archived_tree" in grants
        ):
            row["archivedDeleteRoot"] = item.native_id
        read = occurrence.states
        if read is not None and "firstUnread" in (position := object_value(read)):
            row["read"] = position["firstUnread"] is None
            if isinstance(revision := position.get("revision"), str) and revision:
                row["readRevision"] = revision
        return row

    async with asyncio.timeout_at(deadline):
        account_at_start = await account_observation(client)
    try:
        async with asyncio.timeout_at(deadline):
            await discover()
            if not readable and "catalog_read_incomplete" in reasons and not any(
                occ.row for _, found in observations for occ in found.values()
            ):
                raise ArchiveError("unavailable")
    except TimeoutError:
        if (not readable and not any(occ.row for _, found in observations for occ in found.values())) or thread or included_threads is not None:
            raise ArchiveError("unavailable") from None
        reasons.add("catalog_read_incomplete")

    grouped: dict[str, list[tuple[str, Occurrence]]] = {}
    for membership, found in observations:
        for ident, occurrence in found.items():
            grouped.setdefault(ident, []).append((membership, occurrence))
            if membership == "pinned":
                pin_order.setdefault(ident, len(pin_order))

    if observed is not None:
        observed.update(grouped)
    for ident, members in grouped.items():
        try:
            async with asyncio.timeout_at(deadline):
                occurrence, archived = await current_member(
                    client, ident, members, pin_section=_PIN_SECTION, resume_sources=CODEX_RESUME_SOURCES
                )
            native = occurrence.row
            row = project(native, archived, occurrence)
            if not row or not row.get("pinned") or archived:
                pin_order.pop(ident, None)
        except (TimeoutError, CodexAppServerResponseError, ArchiveError, KeyError, ValueError) as error:
            if isinstance(error, CodexAppServerResponseError) and authorization_lost(error):
                raise
            omitted.add(ident)
            reasons.add("thread_metadata_unresolved")
            if thread or included_threads is not None:
                raise ArchiveError("source_conflict") from None
            continue
        if row:
            rows.append(row)
    # A partial read still requires the enrolled identity at both edges.
    async with asyncio.timeout_at(None if deadline is None else deadline + 0.35):
        if await account_observation(client) != account_at_start:
            raise ArchiveError("source_conflict")
    partial = {"partialReasons": sorted(reasons)}
    rows.sort(key=lambda row: (row["updatedAt"], row["conversation"]["thread"]), reverse=True)
    if pin_order:
        rows.sort(key=lambda row: pin_order.get(row["conversation"]["thread"], float("inf")))
    if app_pins:
        rows.sort(key=lambda r: r["conversation"]["thread"] not in app_pins)
    truncated = not reasons and not defer_cut and len(rows) > _PAGE_SIZE
    if not defer_cut and not app_pins:
        rows = rows[:_PAGE_SIZE]
    if not defer_cut and not thread and included_threads is None:
        headings: dict[str, str] = {}
        for row in rows:
            path = row["cwd"]
            if path not in headings:
                headings[path] = await asyncio.to_thread(_codex_project, path)
            row["project"] = headings[path]
    return {"conversations": rows, "truncated": truncated, **partial}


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
        or (operation == "thread.delete_archived_tree") != confirmed
        or not permits(operation)
    ):
        return {"state": "refused"}

    def check() -> None:
        if not permits(operation):
            raise PermissionError

    if operation == "thread.delete_archived_tree":
        return await _delete_archived_tree(client, cwd, thread, dispatch, check)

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


async def _delete_archived_tree(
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
        client, thread, archived=True, current_account=True, sources=CODEX_RESUME_SOURCES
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
    # Codex derives the spawned subtree from this root. Saved side chats
    # need separate authority, so the request does not include them.
    try:
        reply = await client.request("thread/delete", {"threadId": thread}, on_write=check)
    except CodexAppServerResponseError as error:
        if error.is_referenced_delete():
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
    import claude_agent_sdk as sdk

    from ._claude_history import saved_workspace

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
        # Visibility filters may omit children or internal threads. Replacement needs
        # proof of absence at the native address before any picker filtering.
        account_at_start = await account_observation(client)
        for archived in (False, True):
            for sources in ((), CODEX_THREAD_SOURCES):
                if await exact_membership(client, native, archived=archived, current_account=True, sources=sources):
                    return False
        if await account_observation(client) != account_at_start:
            raise ArchiveError("source_conflict")
    return True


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
    deadline = asyncio.get_running_loop().time() + (10.0 if options.recovery_title is not None else _CATALOG_SECONDS)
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
    if provider == "Codex":
        environment = {
            key: os.environ[key]
            for key in ("HOME", "PATH", "USER", "LOGNAME", "LANG", "LC_ALL", "TMPDIR")
            if key in os.environ
        }
        environment["CODEX_HOME"] = str(home)
        os.environ["CODEX_HOME"] = str(home)
        # This observer only reads. The account-action route separately qualifies each effect.
        endpoint = CodexStdioEndpoint(options.executable, environment, 2 if options.operation else 0.15)
        observer = CodexAppServerClient(CodexAppServerConfig(
            endpoint=endpoint, request_policy="observe_only", experimental_api=True
        ))
    if options.recovery_title is not None:
        if provider != "Codex" or not Path(options.cwd).is_absolute() or not options.recovery_title or len(options.recovery_title) > 240:
            raise ArchiveError("unsupported")
        async with asyncio.timeout_at(deadline), observer as client:
            return await _codex_title_thread(client, options.recovery_title, Path(options.cwd), home)
    from . import _app_lifecycle, _thread_order
    from ._app_history import AppHistory, _path
    from ._conversations import _current_row, _records, find_conversation

    retired: set[tuple[str, str, str]] = set()
    records = _records(options.results, options.environment, retired)
    states = {}
    visits_by_app: dict[str, list[dict]] = {}
    fallback_titles = {}
    for record in records:
        visits_by_app.setdefault(record["thread"], []).append(record)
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
    chronological = options.history or options.closed_only
    live = set(options.live_thread) if options.closed_only else set()
    native_live = set(options.live_native) if options.closed_only and provider == "Codex" else live
    omitted: set[str] = set()
    native_threads: dict[str, str] = {}

    def accepts(native: str, archived: bool) -> bool:
        if chronological:
            if (provider != "Codex" and native in native_live) or (provider.lower(), account, native) in retired:
                return False
        if states.get(native, {}).get("state") == "deleted":
            return False
        state = "archived" if archived else states.get(native, {}).get("state", "active")
        if options.shelf == "recent":
            return state in ("active", "settled")
        return not options.shelf or options.shelf == state

    def accepts_native(native: str, archived: bool) -> bool:
        if chronological and native in states:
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

    selected = None
    if thread:
        if options.operation == "thread.delete_archived_tree":
            selected = binding(thread, native=True)
        else:
            selected = binding(thread) or binding(thread, native=True)
    preview = options.page_kind == "saved"
    def app_preview() -> dict:
        from ._app_history import reference_page

        return {
            **reference_page(
                options.results, selected, options.after, options.item, with_activity=True,
                link_index=options.link_index,
            ),
            "thread": {"environmentId": options.environment, "threadId": selected["thread"]},
        }

    if preview:
        if not thread or not options.cwd:
            raise ArchiveError("source_conflict")
        if selected:
            if selected["thread"] != thread:
                raise ArchiveError("source_conflict")
            current = _current_row(options.results, options.environment, thread, visits_by_app[thread], True)
            if current != selected or states[selected["native"]].get("state") == "deleted":
                raise ArchiveError("source_conflict")
            if provider != "Codex":
                return app_preview()
    if (options.item or options.link_index is not None) and not (preview and selected):
        raise ArchiveError("unsupported")
    if selected:
        if selected.get("closedReason"):
            if not options.operation and not options.page_kind:
                return {"conversations": [], "truncated": False, "partialReasons": []}
            raise ArchiveError("unavailable")
        thread = selected["native"]

    def current_visit(known: dict[str, Any]) -> bool:
        visits = visits_by_app[known["thread"]]
        return provider != "Codex" or len(visits) == 1 or known == _current_row(
            options.results, options.environment, known["thread"], visits, True
        )

    def bind_row(row: dict[str, Any]) -> bool:
        identity = row["conversation"]
        if identity["thread"] in states and (known := binding(identity["thread"], native=True)):
            if known.get("closedReason") or not current_visit(known):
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
    excluded_positions: dict[str, tuple] = {}

    def offer(row: dict[str, Any]) -> None:
        ident = row["conversation"]["thread"]
        timestamp = row["updatedAt"]
        if options.shelf == "settled":
            lifecycle = row.get("lifecycle") or {}
            if lifecycle.get("state") != "settled":
                return
            timestamp = lifecycle.get("settledAt") or timestamp
        position = key(timestamp, ident)
        if after is not None and position <= after:
            return
        if ident in live or provider == "Codex" and native_threads.get(ident) in native_live:
            if provider == "Codex" and options.closed_only:
                excluded_positions[ident] = position
            return
        at = bisect_right(ranked, position)
        if at <= _PAGE_SIZE:
            ranked.insert(at, position)
            winners.insert(at, row)
            del ranked[_PAGE_SIZE + 1:]
            del winners[_PAGE_SIZE + 1:]

    def collect(row: dict[str, Any]) -> None:
        native = row["conversation"]["thread"]
        if bind_row(row):
            native_threads[row["conversation"]["thread"]] = native
            offer(row)

    def project(page: dict[str, Any]) -> dict[str, Any]:
        from ._scratch import registration

        visible = []
        ambiguous: set[str] = set()
        for row in page["conversations"]:
            native = row["conversation"]["thread"]
            try:
                if not bind_row(row):
                    continue
            except (ValueError, ArchiveError):
                if provider != "Codex" or thread or included is not None:
                    raise
                omitted.add(native)
                continue
            public = row["conversation"]["thread"]
            other = native_threads.get(public)
            if other is not None and other != native:
                ambiguous.add(public)
                omitted.update((other, native))
            native_threads[public] = native
            visible.append(row)
        if provider == "Codex":
            ambiguous.update(r["thread"] for r in records if r["provider"] == "codex"
                             and r["account"] == account and r["native"] in omitted)
            visible = [r for r in visible if r["conversation"]["thread"] not in ambiguous]
            if chronological:
                for row in visible:
                    offer(row)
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
                    or known["native"] in omitted or app in ambiguous
                    or provider == "Codex" and known["native"] in present_natives
                    or "catalog_read_incomplete" in page.get("partialReasons", ())
                    or known.get("closedReason")
                    or known["provider"] != provider.lower()
                    or known["account"] != account
                    or options.cwd
                    and known["cwd"] != options.cwd
                    or chronological and provider != "Codex" and (known["native"] in native_live or known["native"] in present_natives)
                    or query and not any(query.casefold() in text.casefold() for text in (
                        states[known["native"]].get("title") or known["title"], known["cwd"], app,
                    ))
                    or not accepts(known["native"], False)
                    or provider != "Antigravity" and not AppHistory.empty_visit(options.results, known)
                ):
                    continue
                try:
                    if not current_visit(known):
                        continue
                except ValueError:
                    if thread:
                        raise
                    omitted.add(known["native"])
                    ambiguous.add(app)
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
                if chronological:
                    native_threads[app] = known["native"]
                    offer(extra)
                else:
                    visible.append(extra)
                present.add(app)
        if chronological:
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
        if not chronological and any(row.get("appOnly") for row in visible):
            pins = [r for r in visible if r.get("pinned")]
            visible = pins + sorted(
                (r for r in visible if not r.get("pinned")),
                key=lambda r: r["updatedAt"],
                reverse=True,
            )
        if not chronological:
            visible.sort(key=lambda r: (r.get("lifecycle") or {}).get("pinnedAt", ""), reverse=True)
        if options.shelf == "active" and not chronological:
            _thread_order.sort_rows(visible)
        headings: dict[str, str] = {}
        for row in visible[:_PAGE_SIZE]:
            if provider == "Codex" and not row.get("appOnly") and not options.thread and asyncio.get_running_loop().time() < deadline:
                path = row["cwd"]
                if path not in headings:
                    headings[path] = _codex_project(path)
                row["project"] = headings[path]
            if marker := registration(options.results, Path(row["cwd"])):
                row["project"] = (
                    json.loads(marker.read_bytes())["title"] if marker.exists() else "No project"
                )
        partial = list(page.get("partialReasons", ()))
        if omitted and "thread_metadata_unresolved" not in partial:
            partial.append("thread_metadata_unresolved")
        truncated = not partial and (page["truncated"] or len(visible) > _PAGE_SIZE)
        visible = visible[:_PAGE_SIZE]
        result = {"conversations": visible, "truncated": truncated, "partialReasons": partial}
        if options.closed_only and provider == "Codex":
            result["nativeThreads"] = {r["conversation"]["thread"]: native_threads[r["conversation"]["thread"]] for r in visible}
            relevant = {r["conversation"]["thread"] for r in winners}
            boundary = ranked[-1] if len(ranked) > _PAGE_SIZE else None
            relevant.update(ident for ident, position in excluded_positions.items() if boundary is None or position <= boundary)
            result["writerCandidates"] = {ident: native_threads[ident] for ident in relevant}
        if options.move and not partial and not truncated:
            result["orderPlan"] = _thread_order.plan(visible, json.loads(options.move), options.results, options.environment)
        return result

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
            app_pins=app_pins if not chronological and not thread and included is None else None,
            collect=collect if chronological else None,
            app_titles={k:v["title"] for k,v in states.items() if v.get("title")},
        )
        if options.page_kind:
            return await read_history(ArchiveHome("claude", home), page)
        return project(page)
    grants = load_qualification(options.executable, "codex", options) & CODEX_ACCOUNT_OPERATIONS
    if options.operation and options.operation not in grants:
        return {"state": "refused"}
    async with observer as client:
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
                options.operation == "thread.delete_archived_tree"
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
            deadline=deadline,
            omitted=omitted,
            observed=present_natives,
            defer_cut=True,
            with_pins=not chronological,
            accept=accepts_native,
            app_pins=app_pins if not chronological and not thread and included is None else None,
            app_titles={k:v["title"] for k,v in states.items() if v.get("title")},
            fallback_titles=fallback_titles,
        )
        if preview and selected:
            if not page["conversations"] and (selected["native"] in present_natives or not AppHistory.empty_visit(options.results, selected)):
                raise ArchiveError("source_conflict")
            return app_preview()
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
    parser.add_argument("--history", action="store_true")
    parser.add_argument("--closed-only", action="store_true")
    parser.add_argument("--recovery-title")
    parser.add_argument("--after-activity", default="")
    parser.add_argument("--after-thread", default="")
    parser.add_argument("--live-thread", action="append", default=[])
    parser.add_argument("--live-native", action="append", default=[])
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
        sqlite3.Error,
        OSError,
        subprocess.SubprocessError,
        ImportError,
        ValueError,
        OverflowError,
    ):
        print("retained conversations unavailable", file=sys.stderr)
        raise SystemExit(1) from None
