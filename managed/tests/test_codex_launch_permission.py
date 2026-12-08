import unittest
from types import SimpleNamespace
from unittest.mock import AsyncMock

from skid_managed import _codex_worker_controls as controls
from skid_managed.errors import LaunchRefused


class CodexLaunchPermission(unittest.IsolatedAsyncioTestCase):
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
