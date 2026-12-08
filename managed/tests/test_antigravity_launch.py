import hashlib
import json
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory

from skid_managed._worker_antigravity import _check_policy, check_interactive_settings
from skid_managed._worker_qualification import AntigravityQualification
from skid_managed.errors import LaunchRefused


class AntigravityLaunch(unittest.TestCase):
    def test_new_image_pins_its_own_digest_without_granting_unattended_access(self):
        with TemporaryDirectory() as directory:
            program = Path(directory) / "agy"
            for revision in (b"first", b"updated"):
                image = b"\x7fELF" + revision
                program.write_bytes(image)
                program.chmod(0o700)
                selected = AntigravityQualification.for_launch(program, None, active=True)
                self.assertIsNotNone(selected)
                self.assertEqual(selected.executable_sha256, hashlib.sha256(image).hexdigest())
                self.assertEqual(selected.operations(), {"session.start", "resume"})
                self.assertIsNone(AntigravityQualification.for_launch(program, "0" * 64, active=False))

    def test_interactive_launch_requires_personal_funding_and_workspace_trust(self):
        with TemporaryDirectory() as directory:
            project = Path(directory).resolve()
            settings = project / "settings.json"
            policy = {
                "auth": {"type": "oauth-personal"}, "useG1Credits": False,
                "trustedWorkspaces": [str(project)], "enableTerminalSandbox": True,
                "toolPermission": "request-review",
            }
            settings.write_text(json.dumps(policy))
            _check_policy(settings, project, "interactive-profile")
            for change, reason in (({"trustedWorkspaces": []}, "workspace_untrusted"),
                                   ({"useG1Credits": True}, "subscriber_funding_unverified")):
                settings.write_text(json.dumps(policy | change))
                with self.assertRaisesRegex(LaunchRefused, reason):
                    _check_policy(settings, project, "interactive-profile")

    def test_inventory_checks_policy_without_asking_for_workspace_or_login(self):
        with TemporaryDirectory() as directory:
            home = Path(directory).resolve()
            settings = home / ".gemini/antigravity-cli/skid-managed/settings.json"
            settings.parent.mkdir(parents=True)
            with self.assertRaisesRegex(LaunchRefused, "settings_missing"):
                check_interactive_settings(home, None)
            policy = {
                "auth": {"type": "oauth-personal"}, "useG1Credits": False,
                "trustedWorkspaces": [], "enableTerminalSandbox": True,
                "toolPermission": "request-review",
            }
            settings.write_text(json.dumps(policy))
            check_interactive_settings(home, None)
            with self.assertRaisesRegex(LaunchRefused, "workspace_untrusted"):
                check_interactive_settings(home, home)
            settings.write_text(json.dumps(policy | {"enableTerminalSandbox": False}))
            with self.assertRaisesRegex(LaunchRefused, "unsupported_grant"):
                check_interactive_settings(home, None)
