import json
import os
import sys
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

from skid_managed import worker
from skid_managed._worker_claude import ClaudeWorker
from skid_managed.errors import LaunchRefused


class ClaudeLaunch(unittest.IsolatedAsyncioTestCase):
    async def test_new_installation_uses_workspace_trust_and_current_login(self):
        with TemporaryDirectory() as directory:
            home = Path(directory).resolve()
            account = home / ".claude-work2"
            project = home / "project"
            program = home / ".local/share/claude/versions/99.0.0"
            account.mkdir()
            project.mkdir()
            program.parent.mkdir(parents=True)
            program.write_text(
                "#!/bin/sh\n"
                "case \"$*\" in\n"
                "'auth status --json') cat \"$CLAUDE_CONFIG_DIR/status.json\";;\n"
                "*) exit 1;;\n"
                "esac\n"
            )
            program.chmod(0o700)
            check = ["skid-managed-worker", "--check-executable", "claude", str(program),
                     "--workspace", str(project)]
            with patch.dict(os.environ, {"HOME": str(home), "CLAUDE_CONFIG_DIR": str(account)}):
                with patch.object(sys, "argv", check), self.assertRaises(SystemExit) as refusal:
                    worker.main()
                self.assertEqual(refusal.exception.code, 77)
                (account / ".claude.json").write_text(json.dumps({
                    "projects": {str(project): {"hasTrustDialogAccepted": True}}
                }))
                for options in ([], ["--resume"]):
                    with patch.object(sys, "argv", check + options):
                        worker.main()
                status = account / "status.json"
                status.write_text('{"loggedIn":true}')
                await ClaudeWorker.check_account(program, project)
                status.write_text('{"loggedIn":true,"apiKeySource":"apiKeyHelper"}')
                with self.assertRaisesRegex(LaunchRefused, "credential_route_unverified"):
                    await ClaudeWorker.check_account(program, project)
