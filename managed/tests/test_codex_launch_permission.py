import json
import tempfile
import unittest
from contextlib import asynccontextmanager
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch
from uuid import uuid4

from skid_managed import _worker_codex as codex
from skid_managed import _codex_worker_controls as controls
from skid_managed._session_view import SessionView
from skid_managed.codex_app_server import CodexAppServerResponseError, CodexThread, ManagedCodexEndpoint
from skid_managed.errors import LaunchRefused


class CodexLaunchPermission(unittest.IsolatedAsyncioTestCase):
    async def test_fresh_birth_requires_the_exact_saved_rollout_before_open(self):
        for case, allowed in (("saved", True), ("unpaged", True), ("missing", False), ("wrong_thread", False),
                              ("saved_permission", True), ("wrong_permission", False), ("wrong_sandbox", False)):
            with self.subTest(case=case), tempfile.TemporaryDirectory() as tmp:
                cwd = Path(tmp).resolve()
                thread_id = str(uuid4())
                rollout = cwd / "rollout.jsonl"
                metadata = {"id": thread_id, "cwd": str(cwd), "path": str(rollout),
                            "historyMode": "paginated", "ephemeral": False, "turns": []}
                settings = {"thread": metadata, "cwd": str(cwd)}
                qualified = case in ("saved_permission", "wrong_permission", "wrong_sandbox")
                if qualified:
                    settings.update(activePermissionProfile={"id": ":read-only", "extends": None},
                                    sandbox={"type": "readOnly", "networkAccess": False},
                                    approvalPolicy="untrusted", approvalsReviewer="user")

                async def initialize(agent, **_):
                    if qualified:
                        agent._native_controls = controls._Controls()

                async def request(method, params):
                    if method == "thread/settings/update":
                        self.assertTrue(rollout.is_file())
                        self.assertEqual(params, {"threadId": thread_id, "approvalPolicy": "untrusted", "approvalsReviewer": "user"})
                        record = {"type": "event_msg", "payload": {
                            "type": "thread_settings_applied", "thread_id": thread_id, "thread_settings": {
                                "approval_policy": "on-request" if case == "wrong_permission" else "untrusted",
                                "approvals_reviewer": "user", "active_permission_profile": {"id": ":read-only"},
                                "cwd": str(cwd), "runtime_workspace_roots": [str(cwd)], "collaboration_mode": {"mode": "default"},
                                "permission_profile": {"type": "managed", "network": "restricted", "file_system": {
                                    "type": "restricted", "entries": [{"path": {"type": "special", "value": {"kind": "root"}}, "access": "read"}],
                                }},
                            },
                        }}
                        if case == "wrong_sandbox":
                            record["payload"]["thread_settings"]["permission_profile"] = {"type": "disabled"}
                        with rollout.open("a") as stream:
                            stream.write(json.dumps(record) + "\n")
                        return {}
                    self.assertEqual((method, params), ("thread/read", {"threadId": thread_id, "includeTurns": True}))
                    if case != "missing":
                        rollout.write_text("native rollout\n")
                    if case in ("unpaged", "missing"):
                        raise CodexAppServerResponseError(method, -32601, "list_turns is not supported yet")
                    return {"thread": {**metadata, "id": str(uuid4()) if case == "wrong_thread" else thread_id}}

                client = SimpleNamespace(request=AsyncMock(side_effect=request), drain_managed=AsyncMock(return_value=False))
                client.thread_start = AsyncMock(return_value=CodexThread(client, thread_id, settings))

                @asynccontextmanager
                async def endpoint(*_, **__):
                    yield ManagedCodexEndpoint(cwd / "rpc", SimpleNamespace(), 1)

                @asynccontextmanager
                async def connect(_):
                    yield client

                with (
                    patch.dict("os.environ", {"CODEX_HOME": str(cwd)}),
                    patch.object(codex, "managed_codex_endpoint", endpoint),
                    patch.object(codex, "CodexAppServerClient", connect),
                    patch.object(codex.CodexWorker, "check_account", new_callable=AsyncMock),
                    patch.object(codex.CodexWorker, "_receive", new_callable=AsyncMock),
                    patch.object(codex.CodexWorker, "goal", new_callable=AsyncMock),
                    patch.object(controls, "initialize", initialize),
                    patch.object(controls, "close", new_callable=AsyncMock),
                ):
                    session = SessionView()
                    session.question_files = None
                    opened = codex.CodexWorker.open(cwd / "codex", cwd, session, None, None, None, None, requests=SimpleNamespace())
                    if allowed:
                        async with opened as ready:
                            self.assertEqual(ready.thread_id, thread_id)
                            self.assertTrue(rollout.is_file())
                            if qualified:
                                self.assertIn("thread_settings_applied", rollout.read_text())
                    else:
                        with self.assertRaises(LaunchRefused):
                            async with opened:
                                self.fail("an unproved native rollout became ready")

    async def test_fresh_launch_and_restore_follow_native_permissions(self):
        client = SimpleNamespace(
            metadata={"userAgent": "skid/0.174.0 (Arch Linux)"},
            config=SimpleNamespace(client_name="skid"),
            request=AsyncMock(side_effect=[
                {"config": {}, "origins": {}},
                {"data": [{"id": ":danger-full-access", "allowed": True}], "nextCursor": None},
                {"requirements": None},
            ]),
        )
        preset = await controls.new_thread_permission(client, "/project", "Full access", None, None)
        self.assertEqual(preset["permissions"], ":danger-full-access")
        self.assertEqual(preset["approvalsReviewer"], "user")
        worker = SimpleNamespace(
            effective={
                "activePermissionProfile": {"id": preset["permissions"], "extends": None},
                "sandbox": {"type": "dangerFullAccess"},
                "approvalPolicy": preset["approvalPolicy"],
                "approvalsReviewer": "user",
            },
            _native_controls=controls._Controls(profiles=(":danger-full-access",), requirements={}),
            permits=lambda operation: False,
            act=AsyncMock(),
        )
        await controls.restore_modes(worker, {"permission": "Full access"})
        worker.act.assert_not_awaited()
        worker.effective["sandbox"] = {"type": "readOnly", "networkAccess": False}
        with self.assertRaisesRegex(LaunchRefused, "did not confirm"):
            await controls.restore_modes(worker, {"permission": "Full access"})

    async def test_supervised_delegation_cannot_fall_back_to_workspace_or_full_access(self):
        client = SimpleNamespace(request=AsyncMock(side_effect=[
            {"data": [
                {"id": ":workspace", "allowed": True},
                {"id": ":danger-full-access", "allowed": True},
            ]},
            {"requirements": None},
        ]))
        with self.assertRaisesRegex(LaunchRefused, "compatible with Supervised"):
            await controls.launch_permission(client, "/project", "Supervised")

    async def test_constraints_and_unreadable_requirements(self):
        profiles = {"data": [{"id": ":danger-full-access", "allowed": True}], "nextCursor": None}
        for response, message in [
            ({"requirements": {"allowedApprovalPolicies": ["untrusted"]}}, "no allowed permission"),
            ({}, "omitted its permission requirements"),
        ]:
            with self.subTest(response=response):
                client = SimpleNamespace(request=AsyncMock(side_effect=[profiles, response]))
                with self.assertRaisesRegex(LaunchRefused, message):
                    await controls.launch_permission(client, "/project", "Full access")
