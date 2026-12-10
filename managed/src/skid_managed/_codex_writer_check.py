"""Check the writer-lock contract used by native conversation discovery."""

import asyncio
import fcntl
import os
from pathlib import Path
from uuid import UUID

from .codex_app_server import (
    CodexAppServerClient,
    CodexAppServerConfig,
    CodexAppServerResponseError,
    CodexStdioEndpoint,
)
from .errors import AgentRuntimeDefect, AgentRuntimeError


async def check(executable: Path) -> None:
    home = Path.cwd()
    if (
        not executable.is_absolute()
        or home != Path(os.environ["HOME"]).resolve()
        or home != Path(os.environ["CODEX_HOME"]).resolve()
        or any(home.iterdir())
    ):
        raise ValueError("writer check requires an absolute executable and an empty private home")
    config = CodexAppServerConfig(
        endpoint=CodexStdioEndpoint(
            executable,
            {"HOME": str(home), "CODEX_HOME": str(home), "PATH": os.defpath},
            config_overrides=(
                "features.plugins=false",
                "features.apps=false",
                # thread/start prewarms the model client even without a turn.
                'model_provider="skid_writer_probe"',
                'model_providers.skid_writer_probe={name="Skid writer probe",'
                'base_url="http://127.0.0.1:1/v1",supports_websockets=false,requires_openai_auth=false}',
            ),
        ),
        client_name="skid",
        experimental_api=True,
    )
    async with asyncio.timeout(10), CodexAppServerClient(config) as next_writer:
        async with CodexAppServerClient(config) as owner:
            thread = await owner.thread_start(cwd=str(home))
            if str(UUID(thread.id)) != thread.id:
                raise ValueError("Codex returned an invalid thread id")
            await owner.request("thread/name/set", {"threadId": thread.id, "name": "writer check"})
            locks = home / "thread-writer-locks"
            with (locks / ".coordination.lock").open("rb") as coordination:
                fcntl.flock(coordination, fcntl.LOCK_EX | fcntl.LOCK_NB)
                with (locks / f"{thread.id}.lock").open("rb") as writer:
                    try:
                        fcntl.flock(writer, fcntl.LOCK_SH | fcntl.LOCK_NB)
                    except BlockingIOError:
                        pass
                    else:
                        raise ValueError("Codex did not hold its advertised thread writer lock")
            try:
                await next_writer.thread_resume(thread.id)
            except CodexAppServerResponseError as error:
                if error.code != -32600 or error.detail != f"thread {thread.id} already has an active writer":
                    raise
            else:
                raise ValueError("Codex admitted two writers to the same thread")
        resumed = await next_writer.thread_resume(thread.id)
        if resumed.id != thread.id:
            raise ValueError("Codex did not release the thread to the next writer")


def main(executable: str) -> None:
    try:
        asyncio.run(check(Path(executable)))
    except (
        KeyError, OSError, ValueError, AgentRuntimeDefect, AgentRuntimeError, CodexAppServerResponseError
    ) as error:
        raise SystemExit(f"Codex writer check failed: {error}") from None
    print("codex-writer-locks/1")
