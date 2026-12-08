import os
import unittest
from contextlib import chdir
from pathlib import Path
from tempfile import TemporaryDirectory
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch
from uuid import uuid4

from skid_managed import _codex_writer_check


class CodexWriterCheck(unittest.IsolatedAsyncioTestCase):
    async def test_an_unlocked_writer_file_does_not_qualify_a_provider(self):
        thread = str(uuid4())

        async def materialize(method, params):
            self.assertEqual(method, "thread/name/set")
            self.assertEqual(params["threadId"], thread)
            locks = Path("thread-writer-locks")
            locks.mkdir()
            (locks / ".coordination.lock").touch()
            (locks / f"{thread}.lock").touch()

        owner = AsyncMock()
        owner.thread_start.return_value = SimpleNamespace(id=thread)
        owner.request.side_effect = materialize
        next_writer = AsyncMock()
        context = AsyncMock()
        context.__aenter__.side_effect = [next_writer, owner]
        with (
            TemporaryDirectory() as home,
            chdir(home),
            patch.dict(os.environ, HOME=home, CODEX_HOME=home),
            patch.object(_codex_writer_check, "CodexAppServerClient", return_value=context),
            self.assertRaisesRegex(ValueError, "did not hold"),
        ):
            await _codex_writer_check.check(Path("/example/codex"))
        next_writer.thread_resume.assert_not_awaited()
