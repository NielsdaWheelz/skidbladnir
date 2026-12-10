import json
import sqlite3
import unittest
from contextlib import closing
from pathlib import Path
from tempfile import TemporaryDirectory
from types import SimpleNamespace
from unittest.mock import AsyncMock
from uuid import uuid4

from skid_managed import _retained_conversations as recovery
from skid_managed.archive import ArchiveError


class CodexRecoveryTitle(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        temporary = TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.home = Path(temporary.name)
        self.cwd = self.home / "project"
        (self.cwd / ".git").mkdir(parents=True)
        (self.cwd / ".git" / "HEAD").touch()
        self.db = self.home / "state_5.sqlite"
        with closing(sqlite3.connect(self.db)) as db:
            db.execute("CREATE TABLE threads (id TEXT PRIMARY KEY, name TEXT)")
        self.rows = {}
        self.indexed = set()
        self.archived = set()
        self.foreign = set()
        self.client = SimpleNamespace(metadata={"userAgent": "codex/0.174.0"}, request=AsyncMock(side_effect=self.request))

    def add(self, name, *, indexed=True, archived=False, foreign=False):
        ident = str(uuid4())
        self.rows[ident] = {"id": ident, "name": name, "cwd": str(self.cwd), "path": str(self.home / ident)}
        if indexed:
            self.indexed.add(ident)
            with closing(sqlite3.connect(self.db)) as db:
                db.execute("INSERT INTO threads VALUES (?,?)", (ident, name))
                db.commit()
        if archived:
            self.archived.add(ident)
        if foreign:
            self.foreign.add(ident)
        return ident

    def rename(self, ident, name):
        with (self.home / "session_index.jsonl").open("a") as stream:
            print(json.dumps({"id": ident, "thread_name": name, "updated_at": "now"}), file=stream)

    async def request(self, method, params):
        if method == "account/read":
            return {"account": {"id": "account"}, "requiresOpenaiAuth": True}
        if method == "config/read":
            return {"config": {}}
        if method == "thread/list":
            self.assertTrue(params["currentAccountOnly"])
            return {"data": [
                row for ident, row in self.rows.items()
                if ident not in self.foreign and (ident in self.archived) == params["archived"]
                and (not params.get("useStateDbOnly") or ident in self.indexed)
                and ident in params.get("includedThreadIds", self.rows)
            ]}
        if method == "thread/read":
            self.assertFalse(params["includeTurns"])
            return {"thread": self.rows[params["threadId"]]}
        self.fail(method)

    async def lookup(self, name="shared"):
        return await recovery._codex_title_thread(self.client, name + " | project", self.cwd, self.home)

    async def test_named_db_row_without_journal_is_scoped_and_only_candidates_cross_rpc(self):
        ident = self.add("shared")
        other = self.add("shared", foreign=True)
        self.add("unrelated")
        self.assertEqual(await self.lookup(), {"native": ident})
        lists = [call.args[1] for call in self.client.request.await_args_list if call.args[0] == "thread/list"]
        self.assertEqual(len(lists), 2)
        self.assertTrue(all(p["useStateDbOnly"] and set(p["includedThreadIds"]) == {ident, other} for p in lists))
        self.client.request.assert_any_await("thread/read", {"threadId": ident, "includeTurns": False})

    async def test_render_collision_with_unindexed_archived_name(self):
        self.add("shared")
        other = self.add("sha\u200bred", indexed=False, archived=True)
        self.rename(other, "sha\u200bred")
        self.assertEqual(await self.lookup(), {"reason": "title_not_unique"})
        self.rows[other]["name"] = "renamed"
        self.rename(other, "renamed")
        self.assertEqual(await self.lookup("renamed"), {"reason": "conversation_archived"})
        self.assertIn("native", await self.lookup())

    async def test_contradictory_name_or_changed_destination_cannot_grant(self):
        ident = self.add("shared")
        self.rename(ident, "new name")
        for title in ("shared", "new name"):
            with self.assertRaises(ArchiveError):
                await self.lookup(title)
        self.rename(ident, "shared")

        async def moved(method, params):
            result = await self.request(method, params)
            if method == "thread/read":
                result = {"thread": {**result["thread"], "cwd": "/moved"}}
            return result

        self.client.request.side_effect = moved
        with self.assertRaises(ArchiveError):
            await self.lookup()

    async def test_new_collision_during_exact_read_cannot_grant(self):
        self.add("shared")

        async def changed(method, params):
            if method == "thread/read":
                self.add("shared")
            return await self.request(method, params)

        self.client.request.side_effect = changed
        with self.assertRaises(ArchiveError):
            await self.lookup()

    async def test_incomplete_legacy_catalog_cannot_grant(self):
        self.add("shared")
        self.db.unlink()

        async def incomplete(method, params):
            if method == "thread/list" and params["archived"]:
                raise TimeoutError
            return await self.request(method, params)

        self.client.request.side_effect = incomplete
        with self.assertRaises(TimeoutError):
            await self.lookup()
