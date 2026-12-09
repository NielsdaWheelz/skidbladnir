import json
import sqlite3
from contextlib import closing
from unittest import TestCase
from uuid import uuid4

from skid_managed._app_history import AppHistory, _SCHEMA
from skid_managed._orchestration_history import page
from skid_managed._review_items import block


class SavedPageTest(TestCase):
    def test_frozen_navigation_and_body(self):
        thread = str(uuid4())
        address = {"host": "h", "enrollment": "e", "conversation": {"provider": "codex", "account": "a", "thread": thread}}
        with closing(sqlite3.connect(":memory:")) as db:
            db.executescript(_SCHEMA)
            db.execute("INSERT INTO sessions(id,provider,account,native) VALUES (1,'codex','a','native')")
            def add(n, body="identical", kind="agentMessage", role="assistant", source=None):
                db.execute("INSERT INTO messages VALUES (?,1,'turn',?,?,?,?,?,'live')",
                           (n, str(n), kind, role, body, json.dumps({"cutoff": "end"} if source is None else source)))
            for i in range(1, 16):
                add(i)
            add(16, "private bytes", "unknown", "activity")
            def read(cursor="", view="messages", scope="caller"):
                return page(db, address, scope, view, cursor, lambda *_: {})
            first = read()
            self.assertEqual(len(first["rows"]), 10)
            self.assertEqual(len({r["itemRef"] for r in first["rows"]}), 10)
            add(17, "late")
            prior = read(first["older"])
            self.assertEqual(len(prior["rows"]), 5)
            self.assertEqual(read(prior["newer"])["rows"], first["rows"])
            self.assertEqual(read(first["older"], scope="other")["kind"], "gap")
            self.assertEqual(read(first["older"], view="activity")["kind"], "gap")
            activity = read(view="activity")
            self.assertEqual(activity["rows"][-2]["kind"], "omitted")
            self.assertNotIn("private bytes", str(activity))
            db.execute("DELETE FROM messages WHERE sequence=3")
            self.assertEqual(read(first["older"])["kind"], "gap")
            body = " \n" + "é☘" * 6000 + "\n\t"
            add(18, body)
            large = read()
            parts = [large["rows"][-1]["body"]]
            while token := large.get("itemNext"):
                large = read(token)
                parts.append(large["rows"][0]["body"])
            self.assertEqual("".join(parts), body)
            add(19, body, source={})
            live = read()
            self.assertTrue(live["rows"][-1]["streaming"])
            self.assertEqual(live["rows"][-1]["body"], "")


    def test_native_admission_preserves_senders_across_echoes(self):
        with closing(sqlite3.connect(":memory:")) as db:
            db.executescript(_SCHEMA)
            db.execute("INSERT INTO sessions(id,provider,account,native) VALUES (1,'codex','a','native')")
            history = AppHistory.__new__(AppHistory)
            history.db, history.session, history.provider, history.native = db, 1, "codex", "native"
            history.reserved_positions = {}
            history.ledger_revision = 0
            saved = {"enrollment": "local", "host": "h", "conversation": {"thread": str(uuid4()), "provider": "Codex", "account": "a"}}
            originals = []
            authors = []
            for n in range(2):
                sender = {**saved, "conversation": {**saved["conversation"], "thread": str(uuid4())}}
                action, turn, item = str(uuid4()), str(uuid4()), str(uuid4())
                subject = {"kind": "input", "conversation": saved, "key": {"storeIncarnation": str(uuid4()), "id": action}}
                origin = {"conversation": saved, "sender": sender, "input": subject}
                originals.append(origin)
                author = {"kind": "author", "name": f"author {n}"}
                authors.append(author)
                echo = block("codex", "native", turn, item, "userMessage", "end", "same")
                if n:
                    history.observe(echo)
                self.assertTrue(history.admit(action, turn, item, "same", orchestration_origin=origin, author=author))
                history.observe(echo)
                self.assertFalse(history.admit(action, turn, item, "same", orchestration_origin=origin))
            rows = page(db, saved, "caller", "messages", "", lambda *_: {})["rows"]
            self.assertEqual([row["origin"] for row in rows], originals)
            self.assertEqual([row["body"] for row in rows], ["same", "same"])
            observed = db.execute("SELECT json_extract(source,'$.step.actor') FROM messages ORDER BY sequence")
            self.assertEqual([json.loads(actor) for actor, in observed], authors)

    def test_codex_live_completion_is_independent_of_citation_cutoff(self):
        from types import SimpleNamespace
        from skid_managed._review_view import ReviewView
        from skid_managed._worker_codex import CodexWorker

        with closing(sqlite3.connect(":memory:")) as db:
            db.executescript(_SCHEMA)
            history = AppHistory.__new__(AppHistory)
            history.db, history.session, history.provider = db, 1, "codex"
            history.native, history.thread, history.account = str(uuid4()), str(uuid4()), "a"
            history.reserved_positions = {}
            history.ledger_revision = 0
            db.execute("INSERT INTO sessions(id,provider,account,native) VALUES (1,'codex','a',?)", (history.native,))
            saved = {"enrollment":"e","host":"h","conversation":{"thread":history.thread,"provider":"Codex","account":"a"}}
            view = ReviewView()
            view.history = history
            worker = SimpleNamespace(thread_id=history.native, view=view)
            turn = SimpleNamespace(thread=history.native, id=str(uuid4()), item_observations={})
            item = {"id":"message-1","type":"agentMessage","phase":"final_answer","text":""}
            read = lambda: page(db, saved, "caller", "messages", "", lambda *_:{})["rows"]
            started = SimpleNamespace(params={}, emitted_at_ms=1000, raw=b'{"frame":"started"}')
            completed = SimpleNamespace(params={}, emitted_at_ms=1100, raw=b'{"frame":"completed"}')
            overlap = SimpleNamespace(params={}, emitted_at_ms=1200, raw=b'{"frame":"overlapping start"}')
            CodexWorker._publish(worker, turn, item, live=True, item_complete=False, record=started)
            self.assertTrue(read()[0]["streaming"])
            CodexWorker._publish(worker, turn, {**item,"text":"finished"}, live=False,
                                 item_complete=True, record=completed)
            row, = read()
            self.assertEqual(row["body"], "finished")
            self.assertNotIn("streaming", row)
            journal = json.loads(db.execute("SELECT source FROM messages").fetchone()[0])
            self.assertNotIn("cutoff", journal)
            raw = journal["step"]["raw"]
            original = history.record_page(raw, 0)
            self.assertIsNotNone(original)
            # An overlap cannot erase either the completed body or its observed frame.
            CodexWorker._publish(worker, turn, item, live=True, item_complete=False, record=overlap)
            self.assertEqual(read()[0]["body"], "finished")
            self.assertEqual(history.record_page(raw, 0), original)
            # Old Codex journals admitted a root assistant message only on native completion,
            # with no separate completion field. Confirm the old occurrence using its closed turn.
            db.execute("UPDATE messages SET source=json_remove(source,'$.itemComplete')")
            history.admit(str(uuid4()), turn.id,"user-1","prompt")
            history.remember_turn({"id":turn.id,"state":"done"})
            self.assertEqual(read()[0]["body"], "finished")

    def test_claude_callback_publishes_its_whole_content_slot_without_a_citation(self):
        import asyncio
        from types import SimpleNamespace
        from skid_managed._review_view import ReviewView
        from skid_managed._worker_claude import ClaudeWorker

        with closing(sqlite3.connect(":memory:")) as db:
            db.executescript(_SCHEMA)
            history = AppHistory.__new__(AppHistory)
            history.db, history.session, history.provider = db, 1, "claude"
            history.native, history.thread, history.account = str(uuid4()), str(uuid4()), "a"
            history.reserved_positions = {}
            history.ledger_revision = 0
            db.execute("INSERT INTO sessions(id,provider,account,native) VALUES (1,'claude','a',?)", (history.native,))
            view = ReviewView()
            view.history = history
            worker = SimpleNamespace(thread_id=history.native, session=SimpleNamespace(review_view=view),
                                     streams={}, displaced_streams={}, sent_calls=set(), figure_calls={}, last_assistant={},
                                     mcp_app_capabilities=set())
            turn, ident = str(uuid4()), str(uuid4())
            saved = {"enrollment":"e","host":"h","conversation":{"thread":history.thread,"provider":"Claude","account":"a"}}
            history.admit(str(uuid4()), turn, "user-1", "prompt")
            message = {"type":"assistant", "uuid":ident, "message":{"content":[{"type":"text","text":"finished"}]}}
            asyncio.run(ClaudeWorker._display(worker, message, [turn], ""))
            def last():
                return page(db, saved, "caller", "messages", "", lambda *_:{})["rows"][-1]
            self.assertEqual(last()["body"], "finished")
            self.assertNotIn("streaming", last())
            self.assertIsNone(db.execute("SELECT source->'$.cutoff' FROM messages WHERE role='assistant'").fetchone()[0])
            db.execute("UPDATE messages SET source=json_remove(source,'$.itemComplete') WHERE role='assistant'")
            history.remember_turn({"id":turn,"state":"done"})
            self.assertEqual(last()["body"], "finished")
