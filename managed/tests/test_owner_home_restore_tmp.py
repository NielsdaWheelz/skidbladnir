import asyncio
import json
from pathlib import Path
from tempfile import TemporaryDirectory
from types import SimpleNamespace
from unittest import IsolatedAsyncioTestCase
from unittest.mock import AsyncMock
from uuid import uuid4

from skid_managed._worker_qualification import AntigravityQualification
from skid_managed._worker_review import ReviewInputs
from skid_managed.worker import _SESSION_PROTOCOL, Worker


class OwnerHomeRestore(IsolatedAsyncioTestCase):
    async def test_retained_worker_neither_replays_queue_nor_accepts_background_effects(self):
        with TemporaryDirectory(prefix="agy-") as directory:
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
                available_actions=lambda: [],
                busy=lambda: False,
                qualification_settings=lambda: {"model_provider": "oauth-personal", "session_close": True},
                retire_if_idle=AsyncMock(return_value=True),
            )
            worker = Worker(home, interactive_only=True)
            worker.input_account = account
            worker.conversation = SimpleNamespace(public=public, scope={"provider": "antigravity"}, history=None, switch=False)
            worker.check_operations = AntigravityQualification(None, "b" * 64, None).operations
            worker._turn = AsyncMock()
            running = asyncio.create_task(worker.serve(path, provider))
            prompt = None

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
                self.assertTrue({"resume", "send", "request.answer", "session.retire"} <= grants)
                self.assertNotIn("queue", grants)
                self.assertTrue(json.loads(ledger.read_bytes())["queue_paused"])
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

                prompt = asyncio.create_task(worker.session.ask(
                    "approval", "fixture", "fixture", lambda answer: answer == "allow",
                    operation="request.answer", request_id="fixture-permission", choices=("allow",),
                ))
                await asyncio.sleep(0)
                approval = await call(target | {
                    "op": "interaction-answer", "action_id": str(uuid4()),
                    "interaction_id": worker.session.pending_interactions[0]["id"], "answer": "allow",
                })
                self.assertEqual(approval["state"], "unavailable")
                self.assertFalse(prompt.done())
                retired = await call(target | {"op": "session-retire", "id": str(uuid4())})
                self.assertEqual(retired, {"state": "blocked", "reason": "account_unverified"})

                self.assertEqual(worker.inputs.entries[queued]["state"], "queued")
                self.assertEqual(worker.inputs.entries[queued]["payload"], "unsent fixture input")
                worker._turn.assert_not_called()
                provider.retire_if_idle.assert_not_called()
            finally:
                worker.closed.set()
                if prompt is not None:
                    prompt.cancel()
                    await asyncio.gather(prompt, return_exceptions=True)
                await running
            self.assertFalse(path.exists())
