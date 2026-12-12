"""Durable app-visible messages with their original provider and item addresses."""

from __future__ import annotations

import asyncio
import base64
import hashlib
import json
import sqlite3
from collections import deque
from collections.abc import Awaitable, Callable
from contextlib import closing
from functools import cache
from pathlib import Path
from typing import Any
from uuid import UUID, uuid5

from . import _linked_files, _mcp_apps, _published_html, _reply_figures
from ._question_history import QuestionFiles, SubmittedFiles
from ._requests import MessageQuestion, ReviewQuestionField, decode, encode
from ._review_items import ProposedPlan, block, item_position, projection_version
from ._review_steps import typed_row
from ._worker_review import replace_file

_RAW_LIMIT = 16 << 20
_RAW_PAGE = 32 << 10
PRIOR_NATIVE_COVERAGE_UNVERIFIED = "prior_native_coverage_unverified"

_SCHEMA = """
CREATE TABLE IF NOT EXISTS figure_bytes(
  session INTEGER NOT NULL, item TEXT NOT NULL, revision TEXT NOT NULL, ordinal INTEGER NOT NULL,
  content BLOB NOT NULL, PRIMARY KEY(session,item,revision,ordinal));
CREATE TABLE IF NOT EXISTS app(environment TEXT NOT NULL, thread TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sessions(
  id INTEGER PRIMARY KEY, provider TEXT NOT NULL, account TEXT NOT NULL, native TEXT NOT NULL,
  imported INTEGER, omitted INTEGER, UNIQUE(provider,account,native));
CREATE TABLE IF NOT EXISTS messages(
  sequence INTEGER PRIMARY KEY, session INTEGER NOT NULL, turn TEXT NOT NULL, item TEXT NOT NULL,
  kind TEXT NOT NULL, role TEXT NOT NULL, body TEXT NOT NULL, source TEXT NOT NULL,
  origin TEXT NOT NULL, UNIQUE(session,turn,item,kind));
CREATE TABLE IF NOT EXISTS message_floor(slot INTEGER PRIMARY KEY CHECK(slot=1), sequence INTEGER NOT NULL);
CREATE VIEW IF NOT EXISTS next_message AS SELECT 1 + max(
  coalesce((SELECT max(sequence) FROM messages),0), coalesce((SELECT sequence FROM message_floor WHERE slot=1),0)
) AS sequence;
CREATE TABLE IF NOT EXISTS issue_links(
  address TEXT PRIMARY KEY, link TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS conversation_modes(
  kind TEXT PRIMARY KEY, choice TEXT NOT NULL, visit INTEGER NOT NULL REFERENCES sessions(id),
  prior TEXT);
CREATE TABLE IF NOT EXISTS pending_modes(action TEXT PRIMARY KEY, kind TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS mode_confirmations(action TEXT PRIMARY KEY, digest TEXT NOT NULL, native TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS details(
  session INTEGER NOT NULL, item TEXT NOT NULL, revision TEXT NOT NULL, block TEXT NOT NULL,
  PRIMARY KEY(session,item,revision));
CREATE TABLE IF NOT EXISTS authored(
  action TEXT PRIMARY KEY, session INTEGER NOT NULL, turn TEXT NOT NULL, item TEXT NOT NULL,
  body TEXT NOT NULL, UNIQUE(session,turn,item));
CREATE TABLE IF NOT EXISTS prompt_sources(
  action TEXT PRIMARY KEY, session INTEGER NOT NULL, draft TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS prompt_rewinds(
  action TEXT PRIMARY KEY, source TEXT NOT NULL, digest TEXT NOT NULL, native TEXT NOT NULL, prior_revision INTEGER NOT NULL,
  editor TEXT NOT NULL, state TEXT NOT NULL, reason TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS workflow_outputs(
  action TEXT PRIMARY KEY REFERENCES authored(action), schema_json TEXT NOT NULL,
  digest TEXT NOT NULL, ending TEXT, value_json TEXT);
CREATE TABLE IF NOT EXISTS published_html(
  session INTEGER NOT NULL, turn TEXT NOT NULL, call_id TEXT NOT NULL, digest TEXT NOT NULL,
  reference TEXT NOT NULL, sha256 TEXT NOT NULL, size INTEGER NOT NULL, item TEXT, document BLOB,
  CHECK((item IS NULL)=(document IS NOT NULL)), PRIMARY KEY(session,turn,call_id));
CREATE TABLE IF NOT EXISTS workflow_output_calls(
  session INTEGER NOT NULL, turn TEXT NOT NULL, call_id TEXT NOT NULL, action TEXT NOT NULL,
  PRIMARY KEY(session,turn,call_id));
CREATE TABLE IF NOT EXISTS fork_items(
  sequence INTEGER PRIMARY KEY, public_id TEXT NOT NULL UNIQUE, action TEXT);
CREATE TABLE IF NOT EXISTS context_breaks(
  action TEXT PRIMARY KEY, prior INTEGER NOT NULL, destination INTEGER UNIQUE NOT NULL);
CREATE TABLE IF NOT EXISTS visit_contact(session INTEGER PRIMARY KEY, dispatched INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS empty_visit_settings(session INTEGER PRIMARY KEY, settings TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS empty_aliases(native TEXT PRIMARY KEY, session INTEGER NOT NULL);
CREATE VIEW IF NOT EXISTS turnless_visits AS SELECT s.* FROM sessions s
  WHERE s.imported=0 AND s.omitted=0
    AND NOT EXISTS(SELECT 1 FROM authored WHERE session=s.id)
    AND NOT EXISTS(SELECT 1 FROM messages WHERE session=s.id AND NOT (origin='fresh' AND kind='sessionBoundary'))
    AND NOT EXISTS(SELECT 1 FROM visit_contact WHERE session=s.id AND dispatched=1);
CREATE TABLE IF NOT EXISTS mcp_apps(
  id TEXT PRIMARY KEY, session INTEGER NOT NULL REFERENCES sessions(id), turn TEXT NOT NULL, item TEXT NOT NULL,
  call TEXT NOT NULL, environment TEXT, registration TEXT, metadata TEXT NOT NULL, document BLOB NOT NULL,
  context_text TEXT, context_updated TEXT, context_seen TEXT,
  UNIQUE(session,turn,item));
CREATE TABLE IF NOT EXISTS handoffs(
  id TEXT PRIMARY KEY, source INTEGER NOT NULL, through INTEGER NOT NULL,
  editor TEXT NOT NULL, destination INTEGER, delivered INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS lifecycle(slot INTEGER PRIMARY KEY CHECK(slot=1), body TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS lifecycle_receipts(id TEXT PRIMARY KEY, request TEXT NOT NULL, result TEXT NOT NULL);
"""


def _path(results: Path, thread: str) -> Path:
    if str(UUID(thread)) != thread:
        raise ValueError("invalid app conversation")
    return results / f"conversation-{thread}.sqlite3"


# Skid's stored table and view definitions are its on-disk contract, independent of their rows.
_SCHEMA_ROWS = "SELECT name,sql FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*' ORDER BY name"


@cache
def _current_schema() -> list[tuple[str, str]]:
    with closing(sqlite3.connect(":memory:")) as db:
        db.executescript(_SCHEMA)
        return db.execute(_SCHEMA_ROWS).fetchall()


def open_history(path: Path, owner: tuple[str, str] | None = None) -> sqlite3.Connection:
    if owner is not None and not path.exists():
        with closing(sqlite3.connect(":memory:")) as fresh:
            fresh.executescript(_SCHEMA)
            with fresh:
                fresh.execute("INSERT INTO app VALUES (?,?)", owner)
            replace_file(path, fresh.serialize(), exclusive=True)
    mode = "ro" if owner is None else "rw"
    db = sqlite3.connect(f"{path.absolute().as_uri()}?mode={mode}", uri=True)
    try:
        if db.execute(_SCHEMA_ROWS).fetchall() != _current_schema():
            raise ValueError("incompatible app history schema")
        return db
    except BaseException:
        db.close()
        raise


def _role(kind: str) -> str:
    if kind in {"userMessage", "user"}:
        return "user"
    if kind in {"agentMessage", "assistant", "plan", "proposed_plan"}:
        return "assistant"
    return "activity"


def _message_source(row: dict[str, Any], item_complete: bool | None = None) -> str:
    source = {**row["source"], **{k: row[k] for k in ("detail", "shellLines", "figures", "authoredAction", "step", "role") if row.get(k)}}
    if item_complete is not None:
        source["itemComplete"] = item_complete
    if isinstance(row, _reply_figures.ReplyMarkdown) and row.link_catalog:
        source["linkedFileCatalog"] = row.link_catalog
    return _json(source)


def _json(value: object) -> str:
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def _observed_row(text: str, stored: str) -> dict[str, Any]:
    source = json.loads(stored)
    fields = {
        key: value
        for key in ("step", "role", "detail", "shellLines", "figures", "workId")
        if (value := source.pop(key, None)) is not None
    }
    return {
        "source": source,
        "id": source["item"],
        "visibleText": text,
        "sealed": bool(source.get("cutoff")),
        **fields,
    }


def _original_links(results, environment, app, catalog, origin, provider, account, native, turn, item):
    if not catalog or catalog.get("environment") != environment:
        return None
    owner = catalog["thread"]
    if origin in ("live", "native") and owner == app:
        return catalog
    if origin != "fork" or owner == app:
        return None
    # A fork retains an address. Read the original host's visible app item
    # again, including on selection, so a removed or replaced source expires.
    from ._conversations import _records

    try:
        rows = _records(results, environment, threads={owner})
        if not rows or any(r.get("closedReason") for r in rows):
            return None
        with closing(open_history(_path(results, owner))) as db:
            found = db.execute(
                """SELECT json_extract(m.source,'$.linkedFileCatalog') FROM messages m
                   JOIN sessions s ON m.session=s.id JOIN details d ON d.session=s.id AND d.item=m.item
                   JOIN app ON app.environment=? AND app.thread=?
                   WHERE s.provider=? AND s.account=? AND s.native=? AND m.turn=? AND m.item=?
                   AND m.kind IN ('assistant','agentMessage') AND m.origin IN ('live','native')
                   AND d.revision=? AND json_extract(m.source,'$.detail.revision')=d.revision
                   AND json_extract(d.block,'$.source.turn')=m.turn AND json_extract(d.block,'$.source.itemKind')=m.kind""",
                (environment, owner, provider, account, native, turn, item, catalog["revision"]),
            ).fetchall()
            if len(found) == 1 and found[0][0]:
                original = json.loads(found[0][0])
                if original["thread"] == owner and original["environment"] == environment and original["revision"] == catalog["revision"]:
                    return original
    except (OSError, sqlite3.Error, ValueError):
        pass
    return None


def _stored_question(value: object) -> MessageQuestion | None:
    try:
        value = json.loads(value) if isinstance(value, str) else value
        if isinstance(value, dict):
            # Historical message groups retain their original bytes in storage.
            return decode(MessageQuestion, encode({
                name: part for name, part in value.items() if name not in ("kind", "responseMode")
            }))
    except ValueError:
        return None
    return None


def _question_fields(rows: list[dict]) -> tuple[ReviewQuestionField, ...]:
    return tuple(ReviewQuestionField(
        row["ordinal"], row["question"], tuple(row.get("choices", ())), row.get("allowsAttachments", False),
    ) for row in rows)


class AppHistory:
    @staticmethod
    def ledger_birth(provider: str, native: str) -> list[str | int]:
        return [provider, native, projection_version(provider)]

    def observation_position(self) -> int:
        return self.db.execute("SELECT sequence FROM next_message").fetchone()[0]

    @staticmethod
    def checkout_checkpoints(results: Path, thread: str, launch: str, account: str):
        path = _path(results, thread)
        if not path.exists():
            return []
        with closing(open_history(path)) as db:
            rows = db.execute(
                "SELECT p.action, json_extract(p.draft, '$.checkpoint') FROM prompt_sources p "
                "JOIN sessions s ON p.session=s.id WHERE s.account=? "
                "AND json_extract(p.draft, '$.checkpoint.launch')=? AND (SELECT thread FROM app)=?",
                (account, launch, thread),
            )
            return [(action, json.loads(snapshot)) for action, snapshot in rows]

    def __init__(self, results: Path, binding: dict[str, Any]) -> None:
        self.thread, self.native, self.provider = (
            binding["thread"],
            binding["native"],
            binding["provider"],
        )
        self.account = binding["account"]
        self.ledger_candidate = binding.get("ledgerBirth") == self.ledger_birth(self.provider, self.native)
        self.ledger_ready = False
        self.ledger_revision = 0
        self.results, self.environment = results, binding["environment"]
        self.reserved_positions: dict[str, int] = {}
        self.question_files = QuestionFiles(results, self.account)
        path = _path(results, self.thread)
        owner = binding["environment"], self.thread
        self.db = open_history(path, owner)
        with self.db:
            saved = self.db.execute("SELECT environment,thread FROM app").fetchall()
            if not saved:
                self.db.execute("INSERT INTO app VALUES (?,?)", owner)
            elif saved != [owner]:
                raise ValueError("app history changed scope")
            address = binding["provider"], binding["account"], self.native
            self.db.execute(
                "INSERT OR IGNORE INTO sessions(provider,account,native) VALUES (?,?,?)", address
            )
            self.session: int = self.db.execute(
                "SELECT id FROM sessions WHERE provider=? AND account=? AND native=?", address
            ).fetchone()[0]

    def has_messages(self) -> bool:
        return (
            self.db.execute(
                "SELECT 1 FROM messages WHERE session=? AND role IN ('user','assistant') LIMIT 1",
                (self.session,),
            ).fetchone()
            is not None
        )

    def begin_mode(self, action: str, operation: str) -> None:
        # A crash after native contact must never restore an older broad permission.
        with self.db:
            self.db.execute(
                "INSERT INTO pending_modes VALUES (?,?)",
                (action, "interaction" if operation == "settings.mode" else "permission"),
            )

    def inherit_modes(self, modes: dict[str, str]) -> None:
        with self.db:
            self.db.executemany(
                "INSERT OR IGNORE INTO conversation_modes VALUES (?,?,?,NULL)",
                [(key, modes[key], self.session) for key in ("permission", "interaction")],
            )

    def cancel_mode(self, action: str) -> None:
        with self.db:
            self.db.execute("DELETE FROM pending_modes WHERE action=?", (action,))

    def confirmed_mode(self, action: str, digest: str) -> str | None:
        row = self.db.execute(
            "SELECT native FROM mode_confirmations WHERE action=? AND digest=?", (action, digest)
        ).fetchone()
        return row[0] if row else None

    def remember_mode(
        self, action: str, digest: str, native: str, operation: str, arguments: dict[str, Any], prior: object
    ) -> None:
        """Commit the choice and its provider acknowledgment together."""
        interaction = operation == "settings.mode"
        kind = "interaction" if interaction else "permission"
        choice = arguments["preset" if operation == "settings.permissions" else "mode"]
        if choice == "Full access" and arguments.get("confirm") is not True:
            raise ValueError("full access needs scoped confirmation")
        with self.db:
            self.db.execute("INSERT INTO mode_confirmations VALUES (?,?,?)", (action, digest, native))
            self.db.execute(
                "INSERT OR REPLACE INTO conversation_modes VALUES (?,?,?,?)",
                (
                    kind,
                    choice,
                    self.session,
                    prior if interaction and isinstance(prior, str) else None,
                ),
            )
            self.db.execute(
                """DELETE FROM pending_modes WHERE kind=? AND rowid <=
                   (SELECT rowid FROM pending_modes WHERE action=?)""",
                (kind, action),
            )

    @staticmethod
    def saved_modes(
        results: Path, thread: str, environment: str, provider: str, account: str, native: str
    ) -> dict[str, str]:
        path = _path(results, thread)
        if not path.exists():
            return {}
        with closing(open_history(path)) as db:
            if db.execute("SELECT environment,thread FROM app").fetchall() != [
                (environment, thread)
            ]:
                raise ValueError("conversation policy belongs to a different scope")
            modes: dict[str, str] = {}
            for kind, choice, prior, owner, profile, visit in db.execute(
                """SELECT m.kind,m.choice,m.prior,s.provider,s.account,s.native FROM conversation_modes m
                   JOIN sessions s ON s.id=m.visit"""
            ):
                same_authority = (owner, profile) == (provider, account)
                modes[kind] = (
                    "Supervised" if choice == "Full access" and not same_authority else choice
                )
                if kind == "interaction" and prior and same_authority and visit == native:
                    modes["prior"] = prior
            for (kind,) in db.execute("SELECT DISTINCT kind FROM pending_modes"):
                modes[kind] = "Supervised" if kind == "permission" else "plan"
                modes["unconfirmed_" + kind] = "true"
            return modes

    def link_issue(self, issue: dict[str, str]) -> dict[str, str]:
        key = _json([issue[k] for k in ("projectId", "tracker", "host", "scope", "key")])
        with self.db:
            self.db.execute(
                "INSERT INTO issue_links VALUES (?,?) ON CONFLICT(address) DO UPDATE SET link=excluded.link",
                (key, _json(issue)),
            )
        return issue

    @staticmethod
    def issues(db: sqlite3.Connection) -> list[dict[str, str]]:
        return [json.loads(row[0]) for row in db.execute("SELECT link FROM issue_links ORDER BY rowid")]

    @staticmethod
    def has_local_work(results: Path, thread: str) -> bool:
        with closing(open_history(_path(results, thread))) as db:
            return (
                db.execute(
                    """SELECT EXISTS(SELECT 1 FROM authored)
                       OR EXISTS(SELECT 1 FROM messages WHERE origin='live' AND role='assistant')"""
                ).fetchone()[0]
                == 1
            )

    def retain_detail(self, row: dict[str, Any], text: str) -> None:
        with self.db:
            self._insert_detail(row, text)

    def completed_occurrence(self, row: dict[str, Any]) -> bool:
        address = self._native_address(row)
        if address is None or address[0]:
            return False
        return self.db.execute(
            """SELECT 1 FROM messages WHERE session=? AND turn=? AND item=? AND kind=?
               AND (json_type(source,'$.itemComplete')='true' OR json_type(source,'$.cutoff')='text')""",
            (self.session, *address[1:]),
        ).fetchone() is not None

    def retain_record(self, row: dict[str, Any], raw: bytes) -> None:
        source = row["source"]
        if source["thread"] != self.native or source["provider"] != self.provider or source.get("originThread"):
            return
        address = [source.get("nativeThread"), source["turn"], source["item"], source["itemKind"]]
        if not self._root(row):
            address.append(row.get("workId"))
        item = "raw:" + hashlib.sha256(_json(address).encode()).hexdigest()
        revision = hashlib.sha256(raw).hexdigest()
        step = row.get("step") or {"id": row["id"], "state": "unknown"}
        selected = {"sourceThreadId": self.native, "sourceItemId": item, "revision": revision}
        row["step"] = {**step, "raw": selected}
        retained = {
            "id": row["id"], "role": row.get("role", "step"), "source": source,
            "step": row["step"], "visibleText": "", "sealed": row["sealed"],
            "rawLength": len(raw),
            "rawRecord": base64.b64encode(raw).decode("ascii") if len(raw) <= _RAW_LIMIT else None,
        }
        if row.get("workId"):
            retained["workId"] = row["workId"]
        with self.db:
            # Superseded stream updates are joined into this occurrence; their raw
            # selectors must stop resolving rather than reading a different record.
            self.db.execute("DELETE FROM details WHERE session=? AND item=? AND revision<>?", (self.session, item, revision))
            self.db.execute("INSERT OR IGNORE INTO details VALUES (?,?,?,?)", (self.session, item, revision, _json(retained)))

    def record_page(self, selection: dict[str, Any], offset: int) -> dict[str, Any] | None:
        item = selection["sourceItemId"]
        if not item.startswith("raw:") or offset < 0:
            return None
        native = selection["sourceThreadId"]
        found = self.db.execute(
            """SELECT d.block,s.id,s.account FROM details d JOIN sessions s ON s.id=d.session
               WHERE s.native=? AND d.item=? AND d.revision=? LIMIT 2""",
            (native, item, selection["revision"]),
        ).fetchall()
        if len(found) != 1:
            return None
        stored, session, account = found[0]
        row = json.loads(stored)
        if session != self.session:
            source = row["source"]
            # A former visit remains addressable only through a row this app retained.
            if not self.db.execute(
                """SELECT 1 FROM messages WHERE session=? AND turn=? AND item=? AND kind=?
                   AND origin<>'child' AND json_extract(source,'$.step.raw')=json(?)""",
                (session, source["turn"], source["item"], source["itemKind"], _json(row["step"]["raw"])),
            ).fetchone():
                return None
            source.update(thread=self.native, originThread=native, account=account)
        encoded = row.pop("rawRecord")
        length = row.pop("rawLength")
        if encoded is None:
            return {**row, "raw": {"status": "unavailable"}} if offset == 0 else None
        if offset >= length:
            return None
        end = min(length, offset + _RAW_PAGE)
        # Base64 groups three bytes. Decode and re-encode only the requested page.
        chunk = base64.b64decode(encoded[offset // 3 * 4:(end + 2) // 3 * 4])
        data = base64.b64encode(chunk[offset % 3:offset % 3 + end - offset]).decode("ascii")
        return {**row, "raw": {
            "status": "present", "sha256": selection["revision"], "length": length, "offset": offset, "data": data,
        }}

    def _insert_detail(self, row: dict[str, Any], text: str, *, revision: str = "", private: dict | None = None) -> None:
        revision = revision or hashlib.sha256(text.encode()).hexdigest()
        item = row["source"]["item"]
        row["detail"] = {"sourceThreadId": self.native, "sourceItemId": item, "revision": revision}
        self.db.execute(
            "INSERT OR IGNORE INTO details VALUES (?,?,?,?)",
            (self.session, item, revision, _json({**row, **(private or {}), "visibleText": text})),
        )

    def local_reply(self, row: _reply_figures.ReplyMarkdown, revision: str) -> bool:
        source = row["source"]
        if source.get("originThread") or source["provider"] != self.provider:
            return False
        # A native archive may present the completed item before the live feed.
        # Bind it to a locally admitted turn or a previously verified occurrence.
        current = self.db.execute(
            """SELECT origin,json_extract(source,'$.linkedFileCatalog.revision') FROM messages
               WHERE session=? AND turn=? AND item=? AND kind=?""",
            (self.session, source["turn"], source["item"], source["itemKind"]),
        ).fetchone()
        if current and current[0] not in ("live", "native"):
            return False
        if row.completed_here or current and current[1] == revision:
            return True
        return bool(row["sealed"] and self.db.execute(
            "SELECT 1 FROM authored WHERE session=? AND turn=? LIMIT 1",
            (self.session, source["turn"]),
        ).fetchone())

    def item_detail(
        self, selection: dict[str, Any], *, link_index: int | None = None, require_current: bool = False
    ) -> dict[str, Any] | None:
        if selection["sourceItemId"].startswith("raw:"):
            return None
        found = self.db.execute(
            """SELECT d.block,s.id,s.account,s.native FROM details d JOIN sessions s ON s.id=d.session
               WHERE s.native=? AND d.item=? AND d.revision=? LIMIT 2""",
            (selection["sourceThreadId"], selection["sourceItemId"], selection["revision"]),
        ).fetchall()
        if len(found) != 1:
            return None
        raw, session, account, native = found[0]
        row = json.loads(raw)
        row.pop("linkedFiles", None)
        if require_current or row.get("figures") or row["source"]["itemKind"] in {"assistant", "agentMessage"}:
            current = self.db.execute(
                """SELECT json_extract(source,'$.detail.revision'),json_extract(source,'$.linkedFileCatalog'),origin FROM messages
                   WHERE session=? AND item=? AND turn=? AND kind=?""",
                (session, selection["sourceItemId"], row["source"]["turn"], row["source"]["itemKind"]),
            ).fetchone()
            revision = current[0] if current else ""
            if require_current and revision != selection["revision"]:
                return None
            if revision and revision != selection["revision"]:
                row["superseded"] = True
            if current and revision == selection["revision"] and current[1]:
                source = row["source"]
                catalog = _original_links(self.results, self.environment, self.thread, json.loads(current[1]),
                                          current[2], source["provider"], account, native, source["turn"], source["item"])
                if catalog:
                    _linked_files.project(row, catalog, link_index)
        if session != self.session:
            source = row["source"]
            if not self.db.execute(
                "SELECT 1 FROM messages WHERE session=? AND turn=? AND item=? AND kind=?",
                (session, source["turn"], source["item"], source["itemKind"]),
            ).fetchone():
                return None
            source.update(thread=self.native, originThread=native, account=account)
        return row

    def discard_turns(self, removed: set[str]) -> None:
        """Drop the native cut in the caller's transaction, regardless of local observation order."""
        if not removed:
            return
        self.ledger_revision += 1
        # Pagination and handoff watermarks must never address future messages.
        self.db.execute(
            """INSERT INTO message_floor VALUES(1,(SELECT coalesce(max(sequence),0) FROM messages))
               ON CONFLICT(slot) DO UPDATE SET sequence=max(sequence,excluded.sequence)"""
        )
        scope = self.session, _json(sorted(removed))
        for table in ("messages", "published_html", "mcp_apps"):
            self.db.execute(f"DELETE FROM {table} WHERE session=? AND turn IN (SELECT value FROM json_each(?))", scope)
        self.db.execute(
            """DELETE FROM details WHERE session=?
               AND json_extract(block,'$.source.turn') IN (SELECT value FROM json_each(?))""", scope,
        )
        self.db.execute(
            """DELETE FROM figure_bytes WHERE session=? AND NOT EXISTS (
                   SELECT 1 FROM details d WHERE d.session=figure_bytes.session
                   AND d.item=figure_bytes.item AND d.revision=figure_bytes.revision)""", (self.session,),
        )

    def admit(
        self,
        action: str,
        turn: str,
        item: str,
        body: str,
        *,
        output_schema: dict[str, Any] | None = None,
        orchestration_origin: dict[str, Any] | None = None,
        author: dict[str, str] | None = None,
        digest: str = "",
        app_context: dict | None = None,
        clear_app_context: bool = False,
    ) -> bool:
        """A native admission binds the app-authored words to the actual user item."""
        args = action, self.session, turn, item, body
        with self.db:
            inserted = self.db.execute("INSERT OR IGNORE INTO authored VALUES (?,?,?,?,?)", args)
            if output_schema is not None:
                self.db.execute(
                    "INSERT OR IGNORE INTO workflow_outputs(action,schema_json,digest) VALUES(?,?,?)",
                    (action, _json(output_schema), digest),
                )
            if inserted.rowcount:
                if clear_app_context:
                    self.db.execute(
                        """UPDATE mcp_apps SET context_text=NULL,context_updated=NULL,context_seen=NULL
                           WHERE session=(SELECT prior FROM context_breaks WHERE action=? AND destination=?)""",
                        (action, self.session),
                    )
                elif app_context:
                    from ._mcp_app_context import acknowledge

                    acknowledge(self, app_context)
                if body:
                    kind = "userMessage" if self.provider == "codex" else "user"
                    row = typed_row(block(self.provider, self.native, turn, item, kind, None, body),
                                    "prompt", {}, actor="author", observed=True)
                    if author is not None:
                        row["step"]["actor"] = author
                    if orchestration_origin is not None:
                        row["source"]["orchestrationOrigin"] = orchestration_origin
                    self.db.execute(
                        """INSERT INTO messages(sequence,session,turn,item,kind,role,body,source,origin)
                           VALUES (coalesce(?,(SELECT sequence FROM next_message)),?,?,?,?,'user',?,?,'live') ON CONFLICT(session,turn,item,kind)
                           DO UPDATE SET body=excluded.body,source=json_patch(
                               CASE WHEN ? THEN json_set(messages.source,'$.step.actor',json_extract(excluded.source,'$.step.actor'))
                                   ELSE messages.source END,
                               json_patch('{}',json_object('orchestrationOrigin',json_extract(excluded.source,'$.orchestrationOrigin'))))""",
                        (self.reserved_positions.get(item), self.session, turn, item, kind, body, _message_source(row), author is not None),
                    )
                    self.reserved_positions.pop(item, None)
                    self.ledger_revision += 1
                return True
            same = self.db.execute(
                "SELECT 1 FROM authored WHERE action=? AND session=? AND turn=? AND item=? AND body=?",
                args,
            ).fetchone()
            if not same:
                raise ValueError("app message admission changed")
            return False

    def _root(self, row: dict[str, Any]) -> bool:
        source = row["source"]
        # Codex work scopes every root message to its own native turn.
        return (
            item_position(row) is not None
            and source["thread"] == self.native
            and not source.get("nativeThread")
            and (
                not row.get("workId")
                or self.provider == "codex"
                and row["workId"] == source["turn"]
            )
        )

    def _native_address(self, row: dict[str, Any]) -> tuple[str, str, str, str] | None:
        source = row["source"]
        if source.get("provider") != self.provider or source.get("originThread"):
            return None
        if self._root(row):
            return "", source["turn"], source["item"], source["itemKind"]
        work = row.get("workId")
        if (
            not isinstance(work, str)
            or not work
            or source.get("thread") != self.native
            or item_position(row) is None
            or self.provider == "codex"
            and source.get("nativeThread") != work
            or self.provider == "claude"
            and not source.get("ledgerChild")
            and not source["item"].startswith("agent:")
            or self.provider not in ("codex", "claude")
        ):
            return None
        # Physical child keys cannot collide with native root or sibling rows.
        return work, source["turn"], source["item"], "child:" + _json([work, source["itemKind"]])

    def _question_activity(self, item: str, answer: SubmittedFiles) -> None:
        kind = "questionAttachments" if answer.request else "promptAttachments"
        source = {"kind": "pane-output", "itemKind": kind, "item": item}
        if answer.request:
            source["request"] = answer.request
        self.db.execute(
            """INSERT OR IGNORE INTO messages(sequence,session,turn,item,kind,role,body,source,origin)
               VALUES ((SELECT sequence FROM next_message),?,?,?,?,'activity',?,?,'question')""",
            (self.session, answer.turn, item, kind, answer.body, _json(source)),
        )

    def sync_question_files(self) -> None:
        owners = self.question_files.history(self.native)
        with self.db:
            rows = self.db.execute(
                "SELECT item FROM messages WHERE session=? AND origin='question'",
                (self.session,),
            ).fetchall()
            for (action,) in rows:
                if action not in owners:
                    self.db.execute(
                        "DELETE FROM messages WHERE session=? AND origin='question' AND item=?",
                        (self.session, action),
                    )
            for action, answer in owners.items():
                self._question_activity(action, answer)

    def inherit(self, results: Path, parent: dict[str, Any], through: str) -> None:
        """Freeze the visible source turns through the selected native run, before the child accepts input."""
        if (
            self.db.execute("SELECT imported FROM sessions WHERE id=?", (self.session,)).fetchone()[
                0
            ]
            is not None
        ):
            return
        copied_questions = self.question_files.history(self.native)
        path = _path(results, parent["thread"])
        with closing(open_history(path)) as source, self.db:
            source.execute("BEGIN")
            if source.execute("SELECT environment,thread FROM app").fetchall() != [
                (parent["environment"], parent["thread"])
            ]:
                raise ValueError("fork source history changed")
            address = parent["provider"], parent["account"], parent["native"], through
            boundary = source.execute(
                """SELECT min(m.sequence) FROM messages m JOIN sessions s ON s.id=m.session
                   WHERE s.provider=? AND s.account=? AND s.native=? AND m.turn=?""",
                address,
            ).fetchone()[0]
            if boundary is None:
                raise ValueError("selected turn is absent from the source app history")
            # A slow result from an older run can follow a later prompt. Choose runs by their
            # first occurrence, then preserve the recorded order of all retained members.
            rows = source.execute(
                """WITH members AS (SELECT session,turn FROM messages GROUP BY session,turn HAVING min(sequence)<=?)
                   SELECT s.provider,s.account,s.native,m.turn,m.item,m.kind,m.role,coalesce(a.body,m.body),
                          m.source,f.public_id,coalesce(a.action,f.action),m.origin
                   FROM messages m JOIN members USING(session,turn) JOIN sessions s ON s.id=m.session
                   LEFT JOIN authored a ON m.role='user' AND a.session=m.session AND a.turn=m.turn AND a.item=m.item
                   LEFT JOIN fork_items f ON f.sequence=m.sequence
                   WHERE m.origin<>'child' ORDER BY m.sequence""",
                (boundary,),
            )
            visits = {}
            for (
                provider,
                account,
                native,
                turn,
                item,
                kind,
                role,
                body,
                original,
                inherited_id,
                action,
                origin,
            ) in rows:
                if kind in ("questionAttachments", "promptAttachments"):
                    if copied := copied_questions.get(item):
                        self._question_activity(item, copied)
                    continue
                address = provider, account, native
                if address not in visits:
                    if native == self.native:
                        raise ValueError("fork returned an original native writer")
                    visits[address] = self.db.execute(
                        "INSERT INTO sessions(provider,account,native) VALUES (?,?,?)", address
                    ).lastrowid
                visit = visits[address]
                copied = json.loads(original)
                if origin != "fork":
                    copied.setdefault("orchestrationSourceApp", parent["thread"])
                if step := copied.get("step"):
                    step.pop("raw", None)
                if catalog := copied.get("linkedFileCatalog"):
                    copied["linkedFileCatalog"] = {key: catalog[key] for key in ("thread", "environment", "revision")}
                original = _json(copied)
                sequence = self.db.execute(
                    """INSERT INTO messages(sequence,session,turn,item,kind,role,body,source,origin)
                       VALUES ((SELECT sequence FROM next_message),?,?,?,?,?,?,?,'fork')""",
                    (visit, turn, item, kind, role, body, original),
                ).lastrowid
                public_id = inherited_id or message_id(
                    parent["thread"], action, provider, account, native, turn, item
                )
                self.db.execute(
                    "INSERT INTO fork_items VALUES (?,?,?)", (sequence, public_id, action)
                )
            # Detail revisions hold the full text behind immutable compact rows.
            details = source.execute("""SELECT s.provider,s.account,s.native,d.item,d.revision,d.block,
                                              json_extract(d.block,'$.source.turn'),json_extract(d.block,'$.source.itemKind')
                                       FROM details d JOIN sessions s ON s.id=d.session WHERE d.item NOT LIKE 'raw:%'""")
            for provider, account, native, item, revision, raw, turn, kind in details:
                if visit := visits.get((provider, account, native)):
                    if not self.db.execute(
                        "SELECT 1 FROM messages WHERE session=? AND turn=? AND item=? AND kind=?",
                        (visit, turn, item, kind),
                    ).fetchone():
                        continue
                    self.db.execute("INSERT INTO details VALUES (?,?,?,?)", (visit, item, revision, raw))
                    images = source.execute(
                        """SELECT b.ordinal,b.content FROM figure_bytes b JOIN sessions s ON s.id=b.session
                           WHERE s.provider=? AND s.account=? AND s.native=? AND b.item=? AND b.revision=?""",
                        (provider, account, native, item, revision),
                    )
                    self.db.executemany(
                        "INSERT INTO figure_bytes VALUES(?,?,?,?,?)",
                        ((visit, item, revision, ordinal, data) for ordinal, data in images),
                    )
            self.db.execute("UPDATE sessions SET imported=0,omitted=0 WHERE id=?", (self.session,))

    def mark_empty(self, settings: Callable[[], dict[str, str]]) -> bool:
        with self.db:
            self.db.execute(
                "INSERT OR IGNORE INTO visit_contact SELECT id,0 FROM turnless_visits WHERE id=?",
                (self.session,),
            )
            empty = bool(
                self.db.execute(
                    "SELECT 1 FROM turnless_visits JOIN visit_contact ON session=id WHERE id=?",
                    (self.session,),
                ).fetchone()
            )
            if empty and self.provider == "codex":
                self.db.execute(
                    "INSERT OR REPLACE INTO empty_visit_settings VALUES (?,?)", (self.session, _json(settings()))
                )
            return empty

    def occupy(self) -> None:
        # Persist potential provider contact before dispatch, even if its reply is lost.
        with self.db:
            self.db.execute(
                """INSERT INTO visit_contact VALUES (?,1)
                   ON CONFLICT(session) DO UPDATE SET dispatched=1 WHERE dispatched=0""",
                (self.session,),
            )
            self.db.execute("DELETE FROM empty_visit_settings WHERE session=?", (self.session,))

    @staticmethod
    def empty_settings(results: Path, row: dict[str, Any]) -> dict[str, str]:
        with closing(sqlite3.connect(_path(results, row["thread"]).as_uri() + "?mode=ro", uri=True)) as db:
            if not db.execute("SELECT 1 FROM sqlite_master WHERE name='empty_visit_settings'").fetchone():
                return {}
            entry = db.execute(
                """SELECT e.settings FROM empty_visit_settings e JOIN turnless_visits v ON v.id=e.session
                WHERE v.provider=? AND v.account=? AND v.native=?""",
                (row["provider"], row["account"], row["native"]),
            ).fetchone()
            return json.loads(entry[0]) if entry else {}

    @staticmethod
    def empty_visit(results: Path, row: dict[str, Any]) -> bool:
        path = _path(results, row["thread"])
        if not path.exists():
            return False
        with closing(open_history(path)) as db:
            return bool(
                db.execute(
                    """SELECT 1 FROM turnless_visits v JOIN visit_contact c ON c.session=v.id
                   WHERE provider=? AND account=? AND native=? AND c.dispatched=0""",
                    (row["provider"], row["account"], row["native"]),
                ).fetchone()
            )

    def replace_empty(self, new_native: str) -> None:
        """Replace only the native address of this proven empty visit. All app ids survive."""
        if str(UUID(new_native)) != new_native or new_native == self.native:
            raise ValueError("replacement native address must be new")
        with self.db:
            changed = self.db.execute(
                """UPDATE sessions SET native=? WHERE id=? AND native=?
                   AND id IN (SELECT v.id FROM turnless_visits v JOIN visit_contact c ON c.session=v.id)
                   AND NOT EXISTS(SELECT 1 FROM empty_aliases WHERE native=?)
                   AND NOT EXISTS(SELECT 1 FROM sessions WHERE native=?)""",
                (new_native, self.session, self.native, new_native, new_native),
            )
            if changed.rowcount != 1:
                raise ValueError("the native visit is no longer proven empty")
            self.db.execute("INSERT INTO empty_aliases VALUES (?,?)", (self.native, self.session))
        self.native = new_native

    def fresh_destination(self, action: str) -> str | None:
        row = self.db.execute(
            "SELECT s.native FROM context_breaks b JOIN sessions s ON s.id=b.destination WHERE b.action=?",
            (action,),
        ).fetchone()
        return row[0] if row else None

    def start_fresh(self, action: str, native: str, settings: dict[str, str]) -> None:
        """Commit the new native address and its visible boundary before dispatching the input."""
        if native == self.native or str(UUID(action)) != action or str(UUID(native)) != native:
            raise ValueError("fresh session did not receive a new native address")
        previous = self.session
        source = {"kind": "pane-output", "itemKind": "sessionBoundary", "item": action}
        with self.db:
            address = self.db.execute(
                "SELECT provider,account FROM sessions WHERE id=?", (previous,)
            ).fetchone()
            destination = self.db.execute(
                "INSERT INTO sessions(provider,account,native,imported,omitted) VALUES (?,?,?,0,0) RETURNING id",
                (*address, native),
            ).fetchone()[0]
            self.db.execute(
                """INSERT INTO messages(sequence,session,turn,item,kind,role,body,source,origin)
                   VALUES ((SELECT sequence FROM next_message),?,?,?,'sessionBoundary','activity','New session',?,'fresh')""",
                (destination, action, action, _json(source)),
            )
            self.db.execute("INSERT INTO visit_contact VALUES (?,0)", (destination,))
            if self.provider == "codex":
                self.db.execute("INSERT INTO empty_visit_settings VALUES (?,?)", (destination, _json(settings)))
            self.db.execute(
                "INSERT INTO context_breaks VALUES (?,?,?)", (action, previous, destination)
            )

        self.session, self.native = destination, native

    @staticmethod
    def context_visits(
        results: Path, thread: str, *, deleted: set[str] | None = None, titles: dict[str,str] | None = None
    ) -> tuple[dict[str, str], set[tuple[str, str, str]]]:
        """Direct resets replace a visit. A provider visited only before the last reset must start fresh."""
        path = _path(results, thread)
        if not path.exists():
            return {}, set()
        with closing(open_history(path)) as db:
            if titles is not None or deleted is not None:
                row = db.execute("SELECT body FROM lifecycle WHERE slot=1").fetchone()
                state = json.loads(row[0]) if row else {}
                if titles is not None and state.get("title"):
                    titles[thread] = state["title"]
                if deleted is not None and state.get("deletedAt"):
                    deleted.add(thread)
                    deleted.update(state.get("deletedSides", ()))
            changes = db.execute(
                """SELECT p.native,n.native,n.id FROM context_breaks b
                   JOIN sessions p ON p.id=b.prior JOIN sessions n ON n.id=b.destination ORDER BY b.destination"""
            ).fetchall()
            # Forks copy other conversations into sessions for display. Only a visit
            # that actually owned this app is retired as a writable native address.
            retired = set(
                db.execute(
                    """SELECT provider,account,native FROM sessions WHERE id<? AND id IN (
                     SELECT source FROM handoffs UNION SELECT destination FROM handoffs
                     UNION SELECT prior FROM context_breaks UNION SELECT destination FROM context_breaks)""",
                    (changes[-1][2] if changes else 0,),
                )
            )
            replacements = {}
            for prior, current, _ in reversed(changes):
                replacements[prior] = replacements.get(current, current)
            for old, provider, account, current in db.execute(
                """SELECT a.native,s.provider,s.account,s.native FROM empty_aliases a
                   JOIN sessions s ON s.id=a.session"""
            ):
                retired.add((provider, account, old))
                replacements[old] = replacements.get(current, current)
            return replacements, retired

    def uses_app_timeline(self) -> bool:
        return self.ledger_ready or self.provider == "antigravity" or bool(
            self.db.execute(
                """SELECT EXISTS(SELECT 1 FROM handoffs WHERE destination IS NOT NULL)
               OR EXISTS(SELECT 1 FROM messages WHERE kind='sessionBoundary') OR EXISTS(SELECT 1 FROM fork_items)"""
            ).fetchone()[0]
        )

    async def merged_page(
        self,
        read: Callable[[str, str], Awaitable[dict[str, Any]]],
        cursor: str,
        direction: str,
        work: str,
    ) -> dict[str, Any]:
        """Insert durable observations where adjacent native rows prove their interval."""
        from ._review_view import WindowExpired

        ascending = direction == "asc"
        order = "ASC" if ascending else "DESC"
        upper = self.db.execute("SELECT sequence FROM next_message").fetchone()[0]
        revision = self.ledger_revision
        if cursor.startswith("mixed:"):
            scope, walk, version, native, offset, frontier, adjacent, fingerprint = json.loads(
                cursor[6:]
            )
            if (scope, walk, version) != (work, direction, revision):
                raise WindowExpired
        else:
            native, offset = cursor, 0
            frontier, adjacent, fingerprint = (0 if ascending else upper), not cursor, ""
        page = await read(native, direction)
        if revision != self.ledger_revision:
            raise WindowExpired
        incoming = page["blocks"]
        following = page["next_cursor"]
        digest = hashlib.sha256(
            _json([following, [(r["source"], r["visibleText"]) for r in incoming]]).encode()
        ).hexdigest()
        if fingerprint and digest != fingerprint:
            raise WindowExpired
        gaps = set(page.get("gaps", ()))
        rows: list[dict[str, Any]] = []
        partial = False

        def insert(until: int) -> None:
            nonlocal frontier, adjacent, partial
            start, end = sorted((frontier, until))
            where = """session=? AND sequence>? AND sequence<? AND coalesce(json_extract(source,'$.workId'),'')=?
                       AND json_extract(source,'$.kind')='item'"""
            args = self.session, start, end, work
            count, app_only = self.db.execute(
                f"SELECT count(*),coalesce(sum(coalesce(json_extract(source,'$.appOnly'),0)),0) FROM messages WHERE {where}",
                args,
            ).fetchone()
            if not count:
                return
            if not adjacent or app_only != count:
                gaps.add("retained_order_unverified")
                adjacent = False
            room = 16 - len(rows)
            found = self.db.execute(
                f"""SELECT sequence,body,source FROM messages WHERE {where}
                    AND json_extract(source,'$.appOnly')=1 ORDER BY sequence {order} LIMIT ?""",
                (*args, room),
            )
            for sequence, body, stored in found:
                frontier = sequence
                row = _observed_row(body, stored)
                if not adjacent:
                    row["unplaced"] = True
                    row["sealed"] = False
                    row["source"].pop("cutoff", None)
                    row["source"].pop("exportOnly", None)
                    row["source"]["displayOnly"] = True
                rows.append(row)
            partial = app_only > room

        while offset < len(incoming) and len(rows) < 16:
            row = incoming[offset]
            stored = None
            retained = None
            whole = not row.get("startByte") and not row.get("moreInItem")
            agrees = whole
            if whole and (address := self._native_address(row)) is not None and address[0] == work:
                stored = self.db.execute(
                    "SELECT sequence,body,source FROM messages WHERE session=? AND turn=? AND item=? AND kind=?",
                    (self.session, *address[1:]),
                ).fetchone()
            if stored is None:
                adjacent = False
            else:
                sequence, body, raw = stored
                retained = _observed_row(body, raw)
                if row["visibleText"] != body or item_position(row) != item_position(retained):
                    gaps.add("retained_item_disagrees")
                    agrees = False
                    adjacent = False
                elif sequence <= frontier if ascending else sequence >= frontier:
                    gaps.add("retained_order_unverified")
                    adjacent = False
                else:
                    insert(sequence)
                    if partial or len(rows) >= 16:
                        break
                    frontier, adjacent = sequence, True
            if agrees:
                row = self.display(row)
                if retained and (step := retained.get("step")):
                    row = {**row, "step": {**step, **(row.get("step") or {})}}
            rows.append(row)
            offset += 1
        if offset == len(incoming) and not following:
            if gaps & {"native_history_unavailable", "native_window_unavailable"}:
                adjacent = False
            insert(upper if ascending else 0)
        if partial or offset < len(incoming):
            position = (native, offset, frontier, adjacent, digest)
        elif following:
            position = (following, 0, frontier, adjacent, "")
        else:
            position = None
        return {
            **page,
            "blocks": rows,
            "previous_cursor": "",
            "gaps": sorted(gaps),
            "next_cursor": "mixed:" + _json([work, direction, revision, *position])
            if position
            else "",
        }

    def recent_warnings(self) -> list[tuple[str, str]]:
        rows = self.db.execute(
            """SELECT kind,body FROM messages WHERE session=? AND turn=?
               AND kind IN ('ledger/warning','ledger/guardianWarning','ledger/configWarning','ledger/deprecationNotice')
               ORDER BY sequence DESC LIMIT 20""",
            (self.session, self.native),
        ).fetchall()
        return [(kind.removeprefix("ledger/"), text) for kind, text in reversed(rows)]

    def remember_turn(self, record: dict) -> None:
        # A prompt owns its native turn's facts across handoff, fork, and rewind.
        with self.db:
            self.db.execute(
                """UPDATE messages SET source=json_set(source,'$.reviewTurn',json(?))
                   WHERE session=? AND turn=? AND role='user' AND json_extract(source,'$.reviewTurn') IS NOT ?""",
                (_json(record), self.session, record["id"], _json(record)),
            )

    async def confirm_codex_rows(
        self,
        page: dict,
        read: Callable[[str, str, list[str]], Awaitable[dict[str, dict[str, Any]]]],
    ) -> None:
        """Seal this page's native whole items in batches, but only after exact readback."""
        session, native, account = self.session, self.native, self.account
        candidates: dict[str, list[dict[str, Any]]] = {}
        for row in page["blocks"]:
            source = row["source"]
            if (
                not row["sealed"]
                and not row.get("startByte")
                and not row.get("moreInItem")
                and self._root(row)
                and source["provider"] == self.provider == "codex"
                and source.get("account", account) == account
                and not source.get("originThread")
                and not source.get("displayOnly")
                and not source.get("exportOnly")
            ):
                candidates.setdefault(source["turn"], []).append(row)
        if not candidates:
            return
        # A prompt owns its observed turn outcome, even when an earlier page shows it.
        settled = {
            turn: candidates[turn]
            for (turn,) in self.db.execute(
                """SELECT DISTINCT turn FROM messages WHERE session=? AND role='user'
                   AND turn IN (SELECT value FROM json_each(?))
                   AND json_extract(source,'$.reviewTurn.id')=turn
                   AND json_extract(source,'$.reviewTurn.state')='done'""",
                (session, _json(list(candidates))),
            )
        }
        if not settled:
            return
        try:
            async with asyncio.timeout(0.25):
                evidence = await asyncio.gather(
                    *(
                        read(native, turn, [row["id"] for row in rows])
                        for turn, rows in settled.items()
                    )
                )
        except TimeoutError:
            return
        if (self.session, self.native, self.account) != (session, native, account):
            return
        with self.db:
            for (turn, rows), verified in zip(settled.items(), evidence, strict=True):
                for row in rows:
                    source = row["source"]
                    match = verified.get(row["id"])
                    if (
                        not match
                        or item_position(match) != item_position(row)
                        or match.get("workId") != turn
                        or match["source"].get("cutoff") != turn
                        or match["source"].get("displayOnly")
                        or match["source"].get("exportOnly")
                        or match["visibleText"] != row["visibleText"]
                    ):
                        continue
                    edits = {
                        key: match[key] for key in ("codeFiles", "editFiles") if match.get(key)
                    }
                    updated = self.db.execute(
                        """UPDATE messages SET source=json_patch(source,?)
                           WHERE session=? AND turn=? AND item=? AND kind=? AND body=?
                             AND json_extract(source,'$.projection')=?
                             AND json_extract(source,'$.cutoff') IS NULL
                             AND NOT (coalesce(json_extract(source,'$.displayOnly'),0)
                                      OR coalesce(json_extract(source,'$.exportOnly'),0))
                             AND EXISTS (SELECT 1 FROM messages prompt
                               WHERE prompt.session=messages.session AND prompt.turn=messages.turn AND prompt.role='user'
                                 AND json_extract(prompt.source,'$.reviewTurn.id')=messages.turn
                                 AND json_extract(prompt.source,'$.reviewTurn.state')='done')""",
                        (
                            _json({"cutoff": turn, **edits}),
                            session,
                            turn,
                            row["id"],
                            source["itemKind"],
                            row["visibleText"],
                            source["projection"],
                        ),
                    )
                    if updated.rowcount:
                        source["cutoff"] = turn
                        row.update(sealed=True, **edits)

    def timeline(self, cursor: str, direction: str) -> dict[str, Any]:
        """Read the app chronology across original native visits."""
        if direction not in ("asc", "desc"):
            raise ValueError("invalid app history direction")
        ascending = direction == "asc"
        if cursor:
            tag, order, key = cursor.split(":")
            if tag != "app" or order != direction or not key.isdigit():
                raise ValueError("invalid app history position")
            after = int(key)
        else:
            after = 0 if ascending else 2**63 - 1
        compare, order = (">", "ASC") if ascending else ("<", "DESC")
        found = self.db.execute(
            f"""SELECT m.sequence,m.session,s.provider,s.account,s.native,m.source,coalesce(a.body,m.body),a.action,m.origin,
                   CASE WHEN json_extract(m.source,'$.detail') IS NULL THEN
                      (SELECT json_extract(d.block,'$.detail') FROM details d WHERE d.session=m.session AND d.item=m.item
                       ORDER BY d.rowid DESC LIMIT 1) END
                FROM messages m JOIN sessions s ON s.id=m.session
                LEFT JOIN authored a ON m.role='user' AND a.session=m.session
                    AND a.turn=m.turn AND a.item=m.item
                WHERE m.sequence {compare} ? AND m.origin<>'child' ORDER BY m.sequence {order} LIMIT 17""",
            (after,),
        ).fetchall()
        blocks = []
        turns = {}
        for _, session, provider, account, native, source_json, body, action, origin, detail in found[:16]:
            source = json.loads(source_json)
            source.pop("itemComplete", None)
            source.pop("orchestrationOrigin", None)
            source.pop("orchestrationSourceApp", None)
            if turn := source.pop("reviewTurn", None):
                if session != self.session:
                    turn["origin"] = {"provider": provider, "account": account, "thread": native}
                turns[session, turn["id"]] = turn
            step = source.pop("step", None)
            if step:
                step.pop("requestId", None)
            role = source.pop("role", None)
            edits = {key: files for key in ("codeFiles", "editFiles") if (files := source.pop(key, None))}
            selected = source.pop("detail", None)
            shell_lines = source.pop("shellLines", [])
            figures = source.pop("figures", [])
            link_catalog = source.pop("linkedFileCatalog", None)
            echoed_action = source.pop("authoredAction", None)
            question = _stored_question(source.pop("messageQuestion", None))
            source.pop("questionPosition", None)
            if source.get("kind") == "pane-output":
                blocks.append(
                    {
                        "id": "pane-output:" + UUID(source["item"]).hex,
                        "source": {
                            "kind": "pane-output",
                            "provider": self.provider,
                            "thread": self.native,
                            **({"itemKind":"sessionBoundary"} if source["itemKind"]=="sessionBoundary" else {}),
                        },
                        "sealed": False,
                        "visibleText": body,
                    }
                )
                continue
            if session != self.session:
                source.update(thread=self.native, originThread=native, account=account)
                # App admission can precede the provider's sealed user echo.
                source.setdefault("cutoff", "app:" + hashlib.sha256(body.encode()).hexdigest())
            row = {
                "id": source["item"],
                "source": source,
                "sealed": bool(source.get("cutoff")),
                "visibleText": body,
                **edits,
                **({"role": role} if role else {}),
                **({"step": step} if step else {}),
            }
            if source.get("itemKind") in {"mcpToolCall", "tool_result"}:
                if app := _mcp_apps.offer(self.db, self.thread, session, source["turn"], source["item"]):
                    row["mcpApp"] = app
            if action or echoed_action:
                row["authoredAction"] = action or echoed_action
            if question:
                row["messageQuestion"] = json.loads(encode(question))
            if figures:
                row["figures"] = figures
            if link_catalog:
                catalog = _original_links(self.results, self.environment, self.thread, link_catalog, origin,
                                          source["provider"], account, native, source["turn"], source["item"])
                if catalog:
                    _linked_files.project(row, catalog)
            if shell_lines:
                row["shellLines"] = shell_lines
            if selected:
                row["detail"] = selected
            elif detail:
                row["detail"] = json.loads(detail)
            blocks.append(row)
        next_cursor = f"app:{direction}:{found[15][0]}" if len(found) > 16 else ""
        page = {"blocks": blocks, "next_cursor": next_cursor, "turns": list(turns.values())}
        gaps = ["native_history_unavailable"] if self.provider == "antigravity" else []
        if (not self.ledger_ready and self.provider != "antigravity") or self.db.execute(
            """SELECT 1 FROM sessions s WHERE s.id<>? AND NOT EXISTS(
                   SELECT 1 FROM turnless_visits v WHERE v.id=s.id) LIMIT 1""", (self.session,),
        ).fetchone():
            # The active writer's coverage cannot establish an earlier visit's.
            gaps.append(PRIOR_NATIVE_COVERAGE_UNVERIFIED)
        if gaps:
            page["gaps"] = gaps
        return page

    def freeze(self, ident: str, editor: dict[str, Any]) -> None:
        contents = _json(
            {k: editor[k] for k in ("segments", "caret", "threadReferences", "restoredFiles") if k in editor}
        )
        with self.db:
            through = self.db.execute("SELECT coalesce(max(sequence),0) FROM messages").fetchone()[
                0
            ]
            self.db.execute(
                "INSERT OR IGNORE INTO handoffs(id,source,through,editor) VALUES (?,?,?,?)",
                (ident, self.session, through, contents),
            )
            if self.db.execute(
                "SELECT source,through,editor FROM handoffs WHERE id=?", (ident,)
            ).fetchone() != (self.session, through, contents):
                raise ValueError("stopped conversation changed")

    def receive(self, ident: str) -> dict[str, Any]:
        with self.db:
            row = self.db.execute(
                "SELECT editor,destination FROM handoffs WHERE id=?", (ident,)
            ).fetchone()
            if not row or row[1] not in (None, self.session):
                raise ValueError("unconfirmed provider handoff")
            self.db.execute("UPDATE handoffs SET destination=? WHERE id=?", (self.session, ident))
            return json.loads(row[0])

    def display(self, row: dict[str, Any]) -> dict[str, Any]:
        raw = getattr(row, "raw", None)
        agrees = True
        if (address := self._native_address(row)) is not None and (step := row.get("step")):
            source = row["source"]
            found = self.db.execute(
                """SELECT body,source FROM messages
                   WHERE session=? AND turn=? AND item=? AND kind=?""",
                (self.session, *address[1:]),
            ).fetchone()
            if found:
                retained = _observed_row(*found)
                agrees = (
                    row["visibleText"] == retained["visibleText"]
                    and item_position(row) == item_position(retained)
                )
                # Archive readback may verify a projection, not replace its observed frame.
                if agrees and not step.get("raw") and (selected := retained.get("step", {}).get("raw")):
                    row["step"] = {**step, "raw": selected}
                if retained["source"].get("displayOnly"):
                    row["source"] = {**source, "displayOnly": True}
        if agrees and raw and not (row.get("step") or {}).get("raw"):
            self.retain_record(row, raw)
        if (
            agrees and (isinstance(row, ProposedPlan | _reply_figures.ReplyMarkdown | _published_html.PublishedCall)
             or getattr(row, "images", None))
            and "detail" not in row and not getattr(row, "completed_here", False)
        ):
            # Claude may first supply a full ExitPlanMode item in its canonical journal.
            # Retain that occurrence along with its revision so an inclusive fork can inherit it.
            self.observe(row, origin="native")
        source = row["source"]
        if (
            row["sealed"] and not row.get("linkedFiles") and self._root(row)
            and source["itemKind"] in {"assistant", "agentMessage"}
        ):
            # A canonical replacement can have no eligible links at all. Expire
            # the previous offer even when this row has no immutable detail.
            address = self.session, source["turn"], source["item"], source["itemKind"]
            if self.db.execute(
                """SELECT 1 FROM messages WHERE session=? AND turn=? AND item=? AND kind=?
                   AND json_type(source,'$.linkedFileCatalog') IS NOT NULL""", address
            ).fetchone():
                with self.db:
                    self.db.execute(
                        """UPDATE messages SET source=json_remove(source,'$.linkedFileCatalog')
                           WHERE session=? AND turn=? AND item=? AND kind=?""", address
                    )
        if source.get("itemKind") in {"mcpToolCall", "tool_result"} and self._root(row):
            app = _mcp_apps.offer(self.db, self.thread, self.session, source["turn"], source["item"])
            if app:
                return {**row, "mcpApp": app}
        if _role(source.get("itemKind", "")) != "user" or not self._root(row):
            return row
        return self._authored_prompt(row)

    def _authored_prompt(self, row: dict[str, Any]) -> dict[str, Any]:
        source = row["source"]
        match = self.db.execute(
            """SELECT a.body,a.action,json_extract(m.source,'$.step.actor')
               FROM authored a LEFT JOIN messages m
               ON m.session=a.session AND m.turn=a.turn AND m.item=a.item AND m.kind=?
               WHERE a.session=? AND a.turn=? AND a.item=?""",
            (source["itemKind"], self.session, source["turn"], source["item"]),
        ).fetchone()
        if not match:
            return row
        result = {**row, "visibleText": match[0], "authoredAction": match[1]}
        if match[2]:
            result["step"] = {**(row.get("step") or {"id": row["id"]}), "actor": json.loads(match[2])}
        return result

    def pending_questions(self, group: str = "") -> tuple[tuple[MessageQuestion, ...], int]:
        rows = self.db.execute(
            """SELECT json_extract(source,'$.messageQuestion') FROM messages
               WHERE session=? AND origin='live' AND kind='agentMessage'
               AND json_type(source,'$.messageQuestion')='object'
               AND json_extract(source,'$.messageQuestion.status') IS NULL
               AND (?='' OR json_extract(source,'$.messageQuestion.id')=?) ORDER BY sequence""",
            (self.session, group, group),
        )
        found: dict[str, MessageQuestion] = {}
        unshown = 0
        for raw, in rows:
            question = _stored_question(raw)
            if question is None or question.id in found:
                unshown += 1
            else:
                found[question.id] = question
        return tuple(found.values()), unshown

    def bind_question_position(self, turn: str, item: str, archived: str, cutoff: str) -> None:
        self.db.execute(
            """UPDATE messages SET source=json_set(source,'$.questionPosition',json_array(?,?))
               WHERE session=? AND turn=? AND item=? AND kind='agentMessage' AND origin='live'
               AND json_type(source,'$.messageQuestion')='object' AND json_type(source,'$.questionPosition') IS NULL""",
            (archived, cutoff, self.session, turn, item),
        )

    def display_question(self, row: dict, fields: list[dict], *, positional: bool) -> None:
        source = row["source"]
        if (
            not self._root(row) or source.get("originThread") or source.get("provider") != self.provider
            or source.get("account", self.account) != self.account
        ):
            return
        key = (
            "json_extract(source,'$.questionPosition')=json_array(?,?)"
            if positional else "item=?"
        )
        address = (source["item"], source["cutoff"]) if positional else (source["item"],)
        matches = self.db.execute(
            f"""SELECT json_extract(source,'$.messageQuestion') FROM messages
                WHERE session=? AND turn=? AND kind='agentMessage' AND origin='live'
                AND json_type(source,'$.messageQuestion')='object' AND {key} LIMIT 2""",
            (self.session, source["turn"], *address),
        ).fetchall()
        if len(matches) == 1:
            if (group := _stored_question(matches[0][0])) and group.fields == _question_fields(fields):
                row["messageQuestion"] = json.loads(encode(group))

    def reserve_positions(self, items: list[str]) -> None:
        """Keep the live arrival order while the provider establishes the exact turn."""
        new = [item for item in items if item not in self.reserved_positions]
        if not new:
            return
        with self.db:
            last = self.db.execute(
                """INSERT OR REPLACE INTO message_floor SELECT 1,sequence+?-1 FROM next_message
                   RETURNING sequence""", (len(new),)
            ).fetchone()[0]
        self.reserved_positions.update(zip(new, range(last - len(new) + 1, last + 1), strict=True))

    def observe(self, row: dict[str, Any], *, origin: str = "live", question: list[dict] | None = None,
                item_complete: bool | None = None) -> None:
        if not self._root(row):
            if origin == "live" and (address := self._native_address(row)) is not None:
                work, turn, item, kind = address
                source = json.loads(_message_source(row))
                source["workId"] = work
                with self.db:
                    changed = self.db.execute(
                        """INSERT INTO messages(sequence,session,turn,item,kind,role,body,source,origin)
                           VALUES ((SELECT sequence FROM next_message),?,?,?,?,'activity',?,?,'child')
                           ON CONFLICT(session,turn,item,kind) DO UPDATE SET body=excluded.body,source=excluded.source
                           WHERE messages.body<>excluded.body OR messages.source<>excluded.source""",
                        (self.session, turn, item, kind, row["visibleText"], _json(source)),
                    )
                if changed.rowcount:
                    self.ledger_revision += 1
            return
        source = row["source"]
        kind = source["itemKind"]
        if _role(kind) == "user":
            row = self._authored_prompt(row)
        reserved = self.reserved_positions.get(source["item"])
        with self.db:
            _reply_figures.retained(self, row)
            if origin == "native" and isinstance(row, _reply_figures.ReplyMarkdown) and "detail" not in row:
                return
            if isinstance(row, ProposedPlan) and "detail" not in row:
                self._insert_detail(row, row.markdown)
            changed = self.db.execute(
                """INSERT INTO messages(sequence,session,turn,item,kind,role,body,source,origin)
                   VALUES (coalesce(?,(SELECT sequence FROM next_message)),?,?,?,?,?,?,?,?) ON CONFLICT(session,turn,item,kind)
                   DO UPDATE SET body=excluded.body,source=json_patch(excluded.source,
                      json_object('reviewTurn',json_extract(messages.source,'$.reviewTurn'),
                                  'orchestrationOrigin',json_extract(messages.source,'$.orchestrationOrigin'),
                                  'itemComplete',json(coalesce(excluded.source->'$.itemComplete',
                                      CASE WHEN messages.body=excluded.body THEN messages.source->'$.itemComplete' END))))
                   WHERE json_type(excluded.source,'$.itemComplete') IS NOT 'false'
                     AND (messages.body<>excluded.body OR messages.source<>excluded.source)
                   AND json_type(messages.source,'$.messageQuestion') IS NULL""",
                (
                    reserved,
                    self.session,
                    source["turn"],
                    source["item"],
                    kind,
                    _role(kind),
                    row["visibleText"],
                    _message_source(row, item_complete),
                    origin,
                ),
            )

            if (
                question and origin == "live" and kind == "agentMessage"
                and self.provider == source.get("provider") == "codex" and not source.get("originThread")
                and source.get("account", self.account) == self.account
            ):
                turn, item = source["turn"], source["item"]
                group = MessageQuestion(
                    message_id(self.thread, None, self.provider, self.account, self.native, turn, item),
                    turn, question[0]["question"], _question_fields(question), allows_attachments=True,
                )
                self.db.execute(
                    """UPDATE messages SET source=json_set(source,'$.messageQuestion',json(?))
                       WHERE session=? AND turn=? AND item=? AND kind='agentMessage' AND origin='live'
                       AND json_type(source,'$.messageQuestion') IS NULL
                       AND NOT EXISTS (SELECT 1 FROM lifecycle WHERE json_extract(body,'$.settledAt') IS NOT NULL)""",
                    (encode(group).decode(), self.session, turn, item),
                )
                self.display_question(row, question, positional=False)
        if changed.rowcount and origin == "live":
            self.ledger_revision += 1
        if reserved is not None:
            del self.reserved_positions[source["item"]]

    async def import_native(
        self, read: Callable[[str, str], Awaitable[dict[str, Any]]], *, adopted: bool
    ) -> None:
        """Adoption keeps the first user request and most recent visible messages."""
        imported = self.db.execute(
            "SELECT imported FROM sessions WHERE id=?", (self.session,)
        ).fetchone()[0]
        if imported is not None:
            return
        count = 0
        first = None
        recent: deque[dict[str, Any]] = deque(maxlen=200)
        if adopted:
            cursor = ""
            seen = set()
            total = 0
            while True:
                page = await read(cursor, "asc")
                for row in page["blocks"]:
                    source = row["source"]
                    if not self._root(row):
                        continue
                    role = _role(source["itemKind"])
                    if role == "activity" or not row["visibleText"]:
                        continue
                    total += len(row["visibleText"].encode())
                    if total > 32 << 20:
                        raise ValueError("native conversation exceeds the visible import limit")
                    count += 1
                    if first is None and role == "user":
                        first = row
                    recent.append(row)
                cursor = page.get("next_cursor", "")
                if not cursor:
                    break
                if cursor in seen:
                    raise ValueError("native import cursor repeated")
                seen.add(cursor)
        if first is not None and first not in recent:
            if len(recent) == 200:
                recent.popleft()
            recent.appendleft(first)
        # One transaction prevents a partially imported prefix from becoming visible.
        with self.db:
            for row in recent:
                _reply_figures.retained(self, row, imported=True)
                if isinstance(row, ProposedPlan):
                    self._insert_detail(row, row.markdown)
                source = row["source"]
                self.db.execute(
                    """INSERT OR IGNORE INTO messages(sequence,session,turn,item,kind,role,body,source,origin)
                       VALUES ((SELECT sequence FROM next_message),?,?,?,?,?,?,?,'imported')""",
                    (
                        self.session,
                        source["turn"],
                        source["item"],
                        source["itemKind"],
                        _role(source["itemKind"]),
                        row["visibleText"],
                        _message_source(row),
                    ),
                )
            self.db.execute(
                "UPDATE sessions SET imported=?,omitted=? WHERE id=?",
                (len(recent), count - len(recent), self.session),
            )


def message_id(
    app: str, action: str | None, provider: str, account: str, native: str, turn: str, item: str
) -> str:
    return action or str(uuid5(UUID(app), _json([provider, account, native, turn, item])))


def reference_page(
    results: Path,
    binding: dict[str, Any],
    cursor: str,
    selected: str = "",
    *,
    with_activity: bool = False,
    link_index: int | None = None,
) -> dict[str, Any]:
    """Read only saved visible text. The caller owns the independent visibility check."""
    if link_index is not None and (type(link_index) is not int or link_index < 0 or not selected or cursor or not with_activity):
        raise ValueError("invalid saved link selection")
    app = binding["thread"]
    scope_key = selected or ("history" if with_activity else "messages")
    path = _path(results, app)
    with closing(open_history(path)) as db:
        if db.execute("SELECT environment,thread FROM app").fetchall() != [
            (binding["environment"], app)
        ]:
            raise ValueError("wrong app history")
        seq, offset, digest = 0, 0, ""
        file_start, file_revision = 0, ""
        if cursor:
            owner, scope, seq, offset, digest, *files = json.loads(
                base64.urlsafe_b64decode(cursor + "=" * (-len(cursor) % 4))
            )
            if (
                owner != app
                or scope != scope_key
                or type(seq) is not int
                or seq < 1
                or type(offset) is not int
                or offset < 0
            ):
                raise ValueError("invalid app history cursor")
            if files:
                file_start, file_revision = files
                if type(file_start) is not int or file_start < 0 or not isinstance(file_revision, str):
                    raise ValueError("invalid link position")
        messages = db.execute(
            """SELECT m.sequence,m.role,coalesce(a.body,m.body),a.action,s.provider,s.account,
                      s.native,m.turn,m.item,m.origin,f.public_id,f.action,mc.id,json_extract(mc.metadata,'$.title'),
                      json_extract(m.source,'$.messageQuestion'),json_extract(m.source,'$.linkedFileCatalog')
               FROM messages m JOIN sessions s ON s.id=m.session
               LEFT JOIN mcp_apps mc ON mc.session=m.session AND mc.turn=m.turn AND mc.item=m.item
               LEFT JOIN fork_items f ON f.sequence=m.sequence
               LEFT JOIN authored a ON m.role='user' AND a.session=m.session AND a.turn=m.turn AND a.item=m.item
               WHERE m.sequence>=? AND m.origin<>'child' AND (? OR m.role IN ('user','assistant'))
                 AND NOT (coalesce(json_extract(m.source,'$.displayOnly'),0)
                      OR coalesce(json_extract(m.source,'$.exportOnly'),0)) ORDER BY m.sequence""",
            (seq, with_activity or bool(selected)),
        )
        rows: list[dict] = []
        question_owners: dict[tuple[str, str], dict[str, SubmittedFiles]] = {}
        left, following = 20000, ""
        link_bytes = _linked_files.PAGE_BYTES
        for (
            number,
            role,
            text,
            action,
            provider,
            account,
            native,
            turn,
            item,
            origin,
            inherited_id,
            inherited_action,
            mcp_id,
            mcp_title,
            question_json,
            linked_files,
        ) in messages:
            if origin == "question":
                scope = account, native
                if scope not in question_owners:
                    question_owners[scope] = QuestionFiles(results, account).history(native)
                if item not in question_owners[scope]:
                    continue
                action = question_owners[scope][item].action
                inherited_id = item
            action = action or inherited_action
            public_id = inherited_id or message_id(
                app, action, provider, account, native, turn, item
            )
            if selected and public_id != selected:
                continue
            if offset and (
                number != seq
                or hashlib.sha256(text.encode()).hexdigest() != digest
                or offset > len(text) or offset == len(text) and not file_revision
            ):
                raise ValueError("saved message changed")
            catalog = None
            if with_activity and linked_files:
                catalog = _original_links(results, binding["environment"], app, json.loads(linked_files),
                                          origin, provider, account, native, turn, item)
            if file_revision and (not catalog or catalog["revision"] != file_revision or number != seq or file_start > len(catalog["entries"])):
                raise ValueError("saved link source changed")
            start = link_index if link_index is not None else file_start
            links, remaining = _linked_files.page(catalog, start, link_bytes, single=link_index is not None) if catalog else ([], link_bytes)
            if not left or len(rows) >= 48 or rows and catalog and start < len(catalog["entries"]) and not links:
                following = _cursor(app, scope_key, number, 0, "")
                break
            part = text[offset : offset + left]
            rows.append(
                {
                    "id": public_id,
                    "role": role,
                    "text": part,
                    "provider": provider,
                    "account": account,
                    "nativeThreadId": native,
                    "nativeTurnId": turn,
                    **({"mcpApp": {"id": mcp_id, "thread": app, "title": mcp_title}} if with_activity and mcp_id else {}),
                    **({"nativeItemId": item} if origin != "question" else {}),
                    "origin": "app" if action else origin,
                    **({"actionId": action} if action else {}),
                }
            )
            if links:
                rows[-1]["linkedFiles"] = links
                link_bytes = remaining
            if (
                question_json and origin == "live" and not inherited_id
                and (not selected or (provider, account, native) == (binding["provider"], binding["account"], binding["native"]))
            ):
                if (group := _stored_question(question_json)) and group.id == public_id:
                    rows[-1]["messageQuestion"] = json.loads(encode(group))
            next_file = start + len(links)
            more_links = catalog and next_file < len(catalog["entries"])
            if link_index is None and (offset + len(part) < len(text) or more_links):
                following = _cursor(
                    app,
                    scope_key,
                    number,
                    offset + len(part),
                    hashlib.sha256(text.encode()).hexdigest(),
                    *([next_file, catalog["revision"]] if catalog else []),
                )
                break
            left -= len(part)
            offset, file_start, file_revision = 0, 0, ""
            if selected:
                break
        if (selected or offset) and not rows:
            raise ValueError("saved message unavailable")
        imports = db.execute(
            "SELECT coalesce(sum(imported),0),coalesce(sum(omitted),0) FROM sessions"
        ).fetchone()
        return {
            "messages": rows,
            **({"issues": AppHistory.issues(db)} if with_activity else {}),
            "next": following,
            "caughtUp": not following,
            "importedMessages": imports[0],
            "omittedMessages": imports[1],
            "source": "app",
        }


def _cursor(app: str, selected: str, seq: int, offset: int, digest: str, *files: int | str) -> str:
    return (
        base64.urlsafe_b64encode(_json([app, selected, seq, offset, digest, *files]).encode())
        .decode()
        .rstrip("=")
    )
