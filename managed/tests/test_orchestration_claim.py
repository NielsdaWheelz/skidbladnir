import asyncio
import json
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock
from uuid import uuid4

from skid_managed._requests import Requests
from skid_managed._worker_codex import CodexWorker
from skid_managed._worker_review import ReviewInputs, replace_file
from skid_managed.worker import Outcome, Worker, _SESSION_PROTOCOL, _valid_review_input


class OrchestrationClaim(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.path = Path(directory.name) / "managed-original.json"
        self.thread, self.native, self.action = (str(uuid4()) for _ in range(3))
        self.scope = {"account": "test", "thread": self.thread, "native": self.native,
                      "policy": {"permission": "Supervised", "interaction": "default"}}
        self.ledger = self.reopen()
        self.request = {
            "op": "review-input", "session_protocol": _SESSION_PROTOCOL,
            "thread": self.thread, "epoch": self.ledger.epoch, "action_id": self.action,
            "digest": "1" * 64, "scope": "note", "brief": "review", "home": self.thread,
            "mode": "queue", "orchestration_mode": "independent", "want_result": True,
        }

    async def asyncSetUp(self):
        self.requests = await self.enterAsyncContext(Requests.open(
            self.path.parent, self.thread, "socket", changed=lambda: None, sent=lambda *_: None,
            stop=asyncio.Event(), replace_file=replace_file, request_files=lambda *_: None,
        ))

    def reopen(self):
        return ReviewInputs(self.path, self.thread, lambda: None, account="test", native_thread=self.native)

    def queue(self):
        self.ledger.reserve(self.request)
        self.ledger.admit_queue(self.action, "review", dispatch_scope=self.scope)

    def test_protocol_freezes_intent(self):
        self.assertTrue(_valid_review_input(self.request, self.thread))
        self.assertFalse(_valid_review_input({**self.request, "observed_root": "other"}, self.thread))
        steer = {**self.request, "mode": "direct", "orchestration_mode": "steer"}
        self.assertFalse(_valid_review_input(steer, self.thread))
        self.assertTrue(_valid_review_input({**steer, "observed_root": "target"}, self.thread))

    async def test_socket_validates_provenance_against_public_conversation(self):
        saved = {"enrollment": "d-" + "a" * 32, "host": "mh-" + "b" * 32,
                 "conversation": {"provider": "Codex", "account": "test", "thread": self.thread}}
        stamp = {"conversation": saved, "input": {"kind": "input", "conversation": saved,
                 "key": {"storeIncarnation": str(uuid4()), "id": self.action}}}
        worker = object.__new__(Worker)
        worker.conversation = SimpleNamespace(public=self.thread)
        worker.provider = SimpleNamespace(thread_id=self.native)
        worker.outputs = None
        worker._review_input = AsyncMock(return_value={"state": "queued", "thread": self.native})
        writes = []
        reader = asyncio.StreamReader()
        reader.feed_data(json.dumps({**self.request, "orchestration_provenance": stamp}).encode() + b"\n")
        writer = SimpleNamespace(write=writes.append, drain=AsyncMock(), close=lambda: None, wait_closed=AsyncMock())
        await worker.request(reader, writer)
        worker._review_input.assert_awaited_once()
        self.assertEqual(worker._review_input.await_args.args[0]["thread"], self.native)
        self.assertEqual(json.loads(writes[0])["thread"], self.thread)

    def test_only_task_returns_capture_a_notice_result(self):
        notice = {**self.request, "orchestration_notice": True}
        self.assertFalse(_valid_review_input(notice, self.thread))
        self.assertTrue(_valid_review_input({**notice, "want_result": False}, self.thread))
        self.assertTrue(_valid_review_input({**notice, "orchestration_task_return": True}, self.thread))
        self.assertFalse(_valid_review_input({**self.request, "orchestration_task_return": True}, self.thread))
        self.assertFalse(_valid_review_input({**notice, "want_result": False, "orchestration_task_return": True}, self.thread))

    def test_replacement_keeps_reservation_epoch_and_claims_once(self):
        self.queue()
        current = self.reopen()
        self.assertFalse(current.data.get("queue_paused"))
        self.assertTrue(current.claim_queued(self.action, self.scope))
        receipt = current.receipt(current.entries[self.action])
        self.assertEqual((receipt["state"], receipt["epoch"], receipt["dispatch_epoch"]),
                         ("claimed", self.ledger.epoch, current.epoch))
        self.assertFalse(current.claim_queued(self.action, self.scope))
        recovered = self.reopen()
        self.assertEqual(recovered.receipt(recovered.entries[self.action])["state"], "unknown")
        self.assertFalse(recovered.claim_queued(self.action, self.scope))

    def test_refuses_changed_grant_before_claim(self):
        self.queue()
        current = self.reopen()
        self.assertFalse(current.claim_queued(self.action, {**self.scope, "policy": {}}))
        self.assertEqual(current.entries[self.action]["state"], "refused")
        self.assertNotIn("dispatch_epoch", current.entries[self.action])

    def test_withdrawn_entry_cannot_be_claimed(self):
        self.queue()
        self.ledger.settle(self.action, "interrupted", reason="queue_removed")
        self.assertFalse(self.ledger.claim_queued(self.action, self.scope))
        self.assertEqual(self.ledger.entries[self.action]["state"], "interrupted")

    def test_explicit_queue_pause_survives(self):
        self.queue()
        self.ledger.data["queue_paused"] = True
        self.ledger.save()
        self.assertTrue(self.reopen().data["queue_paused"])

    async def test_recovered_wire_input_seals_the_actual_epoch(self):
        await self.run_queued_wire()

    async def test_preparing_provider_cannot_write_after_close(self):
        await self.run_queued_wire(close=True)

    async def test_preparing_provider_cannot_write_after_retirement_begins(self):
        await self.run_queued_wire(retire=True)

    async def test_independent_head_advances_before_later_legacy_restart_hold(self):
        await self.run_queued_wire(later_legacy=True)

    async def run_queued_wire(self, *, close=False, retire=False, later_legacy=False):
        calls = []
        worker = Worker(self.path.parent, requests=self.requests, qualified_operations=frozenset({"queue"}))
        worker.inputs = worker.editor = self.ledger
        worker.input_account = "test"
        worker.conversation = SimpleNamespace(history=None, scope={"cwd": "/example"}, public=self.thread)

        async def enqueue(text, action, admitted):
            if close:
                worker.closed.set()
            if retire:
                worker.retiring = "close"
            worker._check_input_owner(action, "queue")
            calls.append(text)
            admitted("native-turn", "native-item")
            return Outcome("answered", answer="exact bytes \n")

        worker.provider = SimpleNamespace(
            thread_id=self.native, root_id=None, connected=True,
            busy=lambda: False, input_blocked=lambda: False, attachment_provider="Codex",
            delegation_modes=lambda: {"permission": "Supervised", "interaction": "default"},
            qualification_settings=lambda: {"sandbox": "read-only", "approval_policy": "on-request"},
            enqueue=enqueue, queued_item=AsyncMock(), recall_queued=AsyncMock(),
        )
        worker._wake_queue = lambda: None
        worker._review_controls = lambda: {"unavailable_modes": {}}
        submitted = await worker._review_input({**self.request, "thread": self.native})
        self.assertEqual(submitted["state"], "queued")
        if later_legacy:
            legacy_id = str(uuid4())
            legacy = {**self.request, "action_id": legacy_id}
            legacy.pop("orchestration_mode")
            self.ledger.reserve(legacy)
            self.ledger.admit_queue(legacy_id, "later legacy input")
        worker.inputs = worker.editor = self.reopen()
        await worker._dispatch_queue()
        entry = worker.inputs.entries[self.action]
        if close or retire:
            self.assertEqual(calls, [])
            self.assertEqual((entry["state"], entry.get("reason")), ("refused", "session_closing"))
            return
        if later_legacy:
            self.assertEqual(worker.inputs.entries[legacy_id]["state"], "queued")
        self.assertEqual((entry["state"], entry.get("reason")), ("accepted", None))
        await worker._dispatch_queue()
        self.assertEqual(calls, ["review"])
        header, answer = (self.path.parent / f"review-{self.action}.result").read_bytes().split(b"\n", 1)
        self.assertEqual(json.loads(header)["epoch"], worker.inputs.epoch)
        self.assertEqual(entry["epoch"], submitted["epoch"])
        self.assertNotEqual(entry["epoch"], worker.inputs.epoch)
        self.assertEqual(answer, b"exact bytes \n")

    async def test_exact_codex_steer_refuses_successor_before_any_rpc(self):
        client = SimpleNamespace(request=AsyncMock())
        adapter = SimpleNamespace(root_id="successor", client=client)
        self.assertIsNone(await CodexWorker.steer_exact(adapter, "review", self.action, "original"))
        client.request.assert_not_awaited()

    async def test_unaddressed_steering_api_gets_no_write(self):
        target = "native-turn"
        self.ledger.reserve({**self.request, "orchestration_mode": "steer",
                             "mode": "direct", "observed_root": target})
        worker = Worker(self.path.parent, requests=self.requests, qualified_operations=frozenset({"steer"}))
        worker.inputs = worker.editor = self.ledger
        worker.conversation = SimpleNamespace(history=None, public=self.thread)
        send = AsyncMock(return_value=("other-turn", "unrelated-item"))
        worker.provider = SimpleNamespace(root_id=target, can_steer=True, connected=True,
                                          attachment_provider="Claude", steer=send,
                                          qualification_settings=lambda: {})
        await worker._review_steer("review", self.action, target)
        send.assert_not_awaited()
        self.assertEqual(self.ledger.entries[self.action]["state"], "refused")


if __name__ == "__main__":
    unittest.main()
