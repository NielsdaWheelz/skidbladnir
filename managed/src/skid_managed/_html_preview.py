"""Render prepared reply HTML with the release's headless browser helper."""

import asyncio
import fcntl
import json
import logging
import math
import os
import signal
import sys
import tempfile
from contextlib import asynccontextmanager
from pathlib import Path

from ._preview_browser_install import executable


@asynccontextmanager
async def _browser_slot(browser: Path):
    # Provider tool servers are separate processes. Two slots bound the host's browsers.
    while True:
        for slot in (0, 1):
            with (browser.parent.parent / f".capture-{slot}.lock").open("ab") as lock:
                try:
                    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except BlockingIOError:
                    continue
                yield lock.fileno()
                return
        await asyncio.sleep(0.1)


async def _render(operation: str, browser: Path, html: str, width: int, appearance: str):
    lib = Path(sys.executable).resolve().parent.parent / "libexec"
    document = json.dumps({"html": html, "width": width, "appearance": appearance}).encode()
    async with _browser_slot(browser) as slot:
        # The helper and browser inherit an empty home and no provider or host credentials.
        with tempfile.TemporaryDirectory(prefix="skid-html-") as home:
            proc = await asyncio.create_subprocess_exec(
                lib / "skid-workflow-node",
                lib / "skid-html-preview.mjs",
                operation,
                browser,
                stdin=asyncio.subprocess.PIPE,
                stdout=asyncio.subprocess.PIPE,
                stderr=asyncio.subprocess.PIPE,
                start_new_session=True,
                pass_fds=(slot,),
                env={"PATH": os.defpath, "HOME": home, "TMPDIR": home, "LANG": "en_US.UTF-8"},
                cwd=home,
            )
            reply = asyncio.create_task(proc.communicate(document))
            try:
                # The helper owns the 6s measure / 20s capture deadlines and its scoped shutdown.
                async with asyncio.timeout(30):
                    output, err = await asyncio.shield(reply)
            except TimeoutError as error:
                raise RuntimeError(
                    "the headless browser helper did not finish within 30 seconds"
                ) from error
            finally:
                try:
                    if proc.returncode is None:
                        try:
                            proc.terminate()
                        except ProcessLookupError:
                            pass
                        try:
                            async with asyncio.timeout(5):
                                await asyncio.shield(reply)
                        except TimeoutError:
                            pass
                finally:
                    # A second cancellation may interrupt graceful shutdown. Always reap
                    # the owned group before releasing its capture slot and profile.
                    try:
                        os.killpg(proc.pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass
                    interrupted = False
                    while not reply.done():
                        try:
                            await asyncio.shield(reply)
                        except asyncio.CancelledError:
                            interrupted = True
                    if interrupted:
                        raise asyncio.CancelledError
            if proc.returncode:
                raise RuntimeError(
                    err.decode(errors="replace").strip()
                    or f"headless browser helper exited with status {proc.returncode}"
                )
            return json.loads(output)


async def preview(html: str, width: int = 728, appearance: str = "dark") -> dict:
    if not isinstance(html, str) or appearance not in ("dark", "light"):
        raise ValueError("preview requires HTML and a light or dark appearance")
    if isinstance(width, bool) or not isinstance(width, (int, float)) or not math.isfinite(width):
        raise ValueError("preview width must be a finite number")
    width = math.floor(min(1600, max(240, width)) + 0.5)
    browser = await executable(acquire=True)
    if browser is None:
        raise RuntimeError("the headless preview browser is unavailable on this host")
    return await _render("preview", browser, html, width, appearance)


async def measure(html: str) -> list[list[int]] | None:
    try:
        browser = await executable(acquire=False)
        if browser is not None:
            # Include a wait behind other captures in the optional publication budget.
            async with asyncio.timeout(6):
                return await _render("measure", browser, html, 728, "dark")
    except TimeoutError:
        logging.getLogger(__name__).warning("reply HTML measurement exceeded six seconds")
    except (OSError, RuntimeError, ValueError) as error:
        logging.getLogger(__name__).warning("could not measure reply HTML: %s", error)
    return None
