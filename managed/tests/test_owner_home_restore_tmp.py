import asyncio
import json
from pathlib import Path
from tempfile import TemporaryDirectory
from types import SimpleNamespace
from unittest import IsolatedAsyncioTestCase
from unittest.mock import AsyncMock
from uuid import uuid4

from skid_managed._requests import Requests
from skid_managed._worker_qualification import AntigravityQualification
from skid_managed._worker_review import ReviewInputs, replace_file
from skid_managed.worker import _SESSION_PROTOCOL, Worker


class OwnerHomeRestore(IsolatedAsyncioTestCase):
    async def test_retained_worker_neither_replays_queue_nor_accepts_background_effects(self):
        directory = self.enterContext(TemporaryDirectory(prefix="agy-"))
        home = Path(directory)
        path = home / "worker.sock"
        ledger = home / f"managed-{path.name}.json"
        public, native, queued = (str(uuid4()) for _ in range(3))
        account = "a" * 64
        inputs = ReviewInputs(ledger, public, lambda: None, account=account, native_thread=native)
        inputs.reserve({"op": "review-input", "action_id": queued, "thread": public, "mode": "queue"})
        inputs.admit_queue(queued, "unsent fixture input")
        self.assertFalse(inputs.data.get("queue_paused"))

        provider = SimpleNamespace(
            connected=True,
            thread_id=native,
            input_blocked=lambda: False,
            blocking_question=False,
            attachment_types=(),
            attachment_provider="Antigravity",
            available_actions=lambda: [],
            busy=lambda: False,
            qualification_settings=lambda: {"model_provider": "oauth-personal", "session_close": True},
            retire_if_idle=AsyncMock(return_value=True),
        )
        requests = await self.enterAsyncContext(Requests.open(
            home, public, path.name, changed=lambda: None, sent=lambda *_: None,
            stop=asyncio.Event(), replace_file=replace_file, request_files=lambda *_: None,
        ))
        requests.begin_binding()
        self.addCleanup(requests.end_binding)
        worker = Worker(home, interactive_only=True, requests=requests)
        worker.input_account = account
        worker.conversation = SimpleNamespace(public=public, scope={"provider": "antigravity"}, history=None, switch=False)
        worker.check_operations = AntigravityQualification(None, "b" * 64, None).operations
        worker._turn = AsyncMock()
        running = asyncio.create_task(worker.serve(path, provider))

        async def call(request: dict) -> dict:
            async with asyncio.timeout(2):
                while True:
                    try:
                        reader, writer = await asyncio.open_unix_connection(path)
                    except (FileNotFoundError, ConnectionRefusedError):
                        await asyncio.sleep(0.005)
                    else:
                        break
                try:
                    writer.write(json.dumps(request).encode() + b"\n")
                    await writer.drain()
                    return json.loads(await reader.readline())
                finally:
                    writer.close()
                    await writer.wait_closed()

        try:
            status = await call({"op": "session-retire-status"})
            self.assertEqual((status["state"], status["reason"]), ("blocked", "account_unverified"))
            epoch = status["epoch"]
            target = {"session_protocol": _SESSION_PROTOCOL, "thread": public, "epoch": epoch}
            grants = worker.qualified_operations
            self.assertTrue({"resume", "send", "session.retire"} <= grants)
            self.assertNotIn("queue", grants)
            retained = json.loads(ledger.read_bytes())
            self.assertTrue(retained["entries"][queued]["restart_paused"])
            self.assertFalse(retained.get("queue_paused"))
            self.assertIsNone(worker.queue_task)

            send = await call(target | {
                "op": "review-input", "mode": "direct", "brief": "background fixture input", "scope": "note",
                "action_id": str(uuid4()), "digest": "c" * 64, "automatic": "schedule",
            })
            self.assertEqual((send["state"], send["reason"]), ("refused", "account_unverified"))
            queue = await call(target | {
                "op": "review-action", "operation": "queue.resume", "target_id": public,
                "action_id": str(uuid4()), "digest": "d" * 64,
            })
            self.assertEqual((queue["state"], queue["reason"]), ("refused", "control_unavailable"))

            protocol = await call({"op": "session-protocol"})
            self.assertEqual(protocol["requests"], "requests/1")
            retired = await call(target | {"op": "session-retire", "id": str(uuid4())})
            self.assertEqual(retired, {"state": "blocked", "reason": "account_unverified"})

            self.assertEqual(worker.inputs.entries[queued]["state"], "queued")
            self.assertEqual(worker.inputs.entries[queued]["payload"], "unsent fixture input")
            worker._turn.assert_not_called()
            provider.retire_if_idle.assert_not_called()
        finally:
            worker.closed.set()
            await running
        self.assertFalse(path.exists())
