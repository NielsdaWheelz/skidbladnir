"""Resolve physical Codex list occurrences to account-visible logical threads."""

from __future__ import annotations

from collections.abc import AsyncIterator, Collection
from dataclasses import dataclass
from itertools import batched
from typing import Any

from ._archive_codec import object_value, string
from .archive import ArchiveError
from .codex_app_server import CodexAppServerClient, CodexAppServerResponseError

PAGE = 100  # Native thread/list page and exact-id filter limits.


def authorization_lost(error: CodexAppServerResponseError) -> bool:
    return error.code in (401, 403, -32001, -32003) or (
        isinstance(error.data, dict) and error.data.get("action") == "relogin"
    )


async def account_observation(client: CodexAppServerClient) -> object:
    response = object_value(await client.request("account/read", {"refreshToken": False}))
    if "account" not in response or type(response.get("requiresOpenaiAuth")) is not bool:
        raise ArchiveError("unsupported")
    return response["account"]


async def pages(client: CodexAppServerClient, params: dict) -> AsyncIterator[tuple[list, dict]]:
    # These releases qualify account filtering and the logical index on this
    # connection. An older server can silently ignore unknown list parameters.
    agent = client.metadata.get("userAgent")
    if not isinstance(agent, str) or not agent.partition(" ")[0].endswith(("/0.174.0", "/0.177.3")):
        raise ArchiveError("unsupported")
    cursors: set[str] = set()
    while True:
        page = object_value(await client.request("thread/list", params))
        rows = page.get("data")
        if not isinstance(rows, list) or len(rows) > params["limit"]:
            raise ArchiveError("unsupported")
        states = page.get("readStates")
        yield rows, object_value(states) if states is not None else {}
        cursor = string(page.get("nextCursor"), optional=True)
        if cursor is None:
            return
        if cursor in cursors:
            raise ArchiveError("source_conflict")
        cursors.add(cursor)
        params = {**params, "cursor": cursor}


@dataclass
class Occurrence:
    # A locator corroborates two observations within this read. It is never an identity.
    indexed: dict | None = None
    current: dict | None = None
    located: bool = False
    checked: bool = False
    states: dict | None = None
    duplicate_index: bool = False

    @property
    def row(self) -> dict | None:
        return self.current if self.located else None


def _summary(row: dict, query: str) -> dict:
    # Full previews and turns can dwarf the catalog itself. Project the preview
    # to its only consumer's predicate while this provider page is in hand.
    fields = ("id", "path", "source", "parentThreadId", "forkedFromId", "threadSource",
              "ephemeral", "status", "cwd", "name", "createdAt", "updatedAt", "section")
    summary = {k: row[k] for k in fields if k in row}
    if not isinstance(summary.get("path"), str):
        summary.pop("path", None)
    if query:
        preview = row.get("preview")
        summary["previewMatches"] = isinstance(preview, str) and query in preview.lower()
        summary["gitInfo"] = row.get("gitInfo")
    return summary


async def indexed_members(
    client: CodexAppServerClient, params: dict, ids: Collection[str], query: str = "",
) -> dict[str, Occurrence]:
    """Read authoritative logical summaries within this exact native scope."""
    result: dict[str, Occurrence] = {}
    for batch in batched(ids, PAGE):
        request = {**params, "includedThreadIds": list(batch), "useStateDbOnly": True}
        async for rows, states in pages(client, request):
            for value in rows:
                row = object_value(value)
                ident = string(row.get("id"), limit=256)
                if ident not in batch:
                    raise ArchiveError("source_conflict")
                if ident in result:
                    result[ident].duplicate_index = True
                    result[ident].located = False
                else:
                    summary = _summary(row, query)
                    result[ident] = Occurrence(indexed=summary, current=summary, located=True, states=states.get(ident))
    return result


async def membership_pages(
    client: CodexAppServerClient,
    params: dict,
    found: dict[str, Occurrence],
    wanted: Collection[str] | None = None,
    query: str = "",
) -> AsyncIterator[None]:
    """Stream a physical membership. Only a scoped current occurrence becomes visible."""
    async for raw, states in pages(client, params):
        physical: dict[str, set[str]] = {}
        for value in raw:
            row = object_value(value)
            ident = string(row.get("id"), limit=256)
            if wanted is not None and ident not in wanted:
                continue
            path = row.get("path")
            locators = physical.setdefault(ident, set())
            if isinstance(path, str) and path:
                locators.add(path)
        new = [ident for ident in physical if ident not in found]
        if new:
            for ident in new:
                found[ident] = Occurrence()
            found.update(await indexed_members(client, params, new, query))
        for ident, paths in physical.items():
            entry = found[ident]
            indexed_path = None if entry.duplicate_index else (entry.indexed or {}).get("path")
            if not entry.checked and (
                not entry.indexed or entry.duplicate_index or bool(paths) and paths != {indexed_path}
            ):
                entry.checked = True
                entry.located = False
                try:
                    response = object_value(await client.request(
                        "thread/read", {"threadId": ident, "includeTurns": False}
                    ))
                    read = object_value(response.get("thread"))
                    entry.current = _summary(read, query) if read.get("id") == ident else None
                except ArchiveError:
                    entry.current = None
                except CodexAppServerResponseError as exc:
                    if authorization_lost(exc):
                        raise
                    entry.current = None
                if indexed_path and (entry.current or {}).get("path") == indexed_path:
                    entry.current = entry.indexed
                    entry.located = True
            path = (entry.current or {}).get("path")
            if path and path in paths:
                entry.located = True
                if entry.states is None:
                    entry.states = states.get(ident)
        yield None


async def exact_membership(
    client: CodexAppServerClient, thread: str, *, archived: bool,
    current_account: bool, sources: tuple[str, ...],
) -> dict[str, Any] | None:
    params = {
        "archived": archived, "currentAccountOnly": current_account, "modelProviders": [],
        "sourceKinds": list(sources), "sortKey": "updated_at", "limit": PAGE,
    }
    # Most exact lookups hit the scoped index. An index miss alone cannot prove absence.
    indexed = []
    async for rows, _ in pages(client, {**params, "includedThreadIds": [thread], "useStateDbOnly": True}):
        indexed.extend(rows)
        if any(object_value(row).get("id") != thread for row in rows):
            raise ArchiveError("source_conflict")
    if len(indexed) == 1:
        return object_value(indexed[0])
    found: dict[str, Occurrence] = {}
    async for _ in membership_pages(client, params, found, {thread}):
        if thread in found and found[thread].row is not None:
            return found[thread].row
    if indexed or thread in found:
        raise ArchiveError("source_conflict")
    return None


async def current_member(
    client: CodexAppServerClient, ident: str, members: list[tuple[str, Occurrence]], *,
    pin_section: str, resume_sources: tuple[str, ...],
) -> tuple[Occurrence, bool]:
    """Reconcile observations of this identity across native source queries."""
    archived = members[-1][0] == "archived"
    occurrence = members[-1][1]
    if any(member.row is None for _, member in members):
        raise ArchiveError("source_conflict")
    for kind, member in members:
        if kind == "pinned" and object_value(member.row.get("section")).get("id") != pin_section:
            raise ArchiveError("source_conflict")

    if any((kind == "archived") != archived for kind, _ in members):
        # An archive transition can cross discovery. Reobserve both sides.
        active = []
        for sources in ((), ("exec", "appServer")):
            if active_row := await exact_membership(
                client, ident, archived=False, current_account=True, sources=sources
            ):
                active.append(active_row)
        saved = await exact_membership(
            client, ident, archived=True, current_account=True, sources=resume_sources
        )
        if bool(active) == bool(saved) or len(active) > 1:
            raise ArchiveError("source_conflict")
        archived = saved is not None
        occurrence = Occurrence(current=saved if archived else active[0], located=True)
    elif len({member.row.get("path") for _, member in members}) > 1:
        # A pin and the ordinary listing may cross a rollover.
        response = object_value(await client.request(
            "thread/read", {"threadId": ident, "includeTurns": False}
        ))
        canonical = object_value(response.get("thread"))
        if canonical.get("id") != ident or not canonical.get("path"):
            raise ArchiveError("source_conflict")
        matches = [member for _, member in members if member.row.get("path") == canonical["path"]]
        if not matches:
            raise ArchiveError("source_conflict")
        occurrence = matches[-1]
    return occurrence, archived
