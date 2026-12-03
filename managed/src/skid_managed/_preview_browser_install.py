"""Acquire the pinned Chrome for Testing shell when an HTML snapshot needs it."""

from __future__ import annotations

import asyncio
import fcntl
import hashlib
import os
import platform
import re
import resource
import shutil
import stat
import subprocess
import sys
import threading
import time
import zipfile
from pathlib import Path
from typing import BinaryIO
from urllib.parse import urlsplit

# Google chrome-for-testing, as pinned by t3 bc0f04da's PreviewBrowser.ts.
_VERSION = "158.0.8127.88"
_ARCHIVES = {
    ("Darwin", "arm64"): (
        "mac-arm64",
        105_060_087,
        "69320f6869c4defbbdac8b8fa83aef65dc63975e83bbd06899b75dbea5c464b3",
    ),
    ("Linux", "x86_64"): (
        "linux64",
        132_091_593,
        "63401333cc587645bfaeea7f0c90958b327d249251e23954a47f30112ca23d5b",
    ),
}
_SHELL = "chrome-headless-shell"
_WAIT_SECONDS = 45
_DOWNLOAD_SECONDS = 15 * 60


def _root(target: str) -> Path:
    cache = Path(os.environ.get("XDG_CACHE_HOME") or "")
    if not cache.is_absolute():
        cache = Path.home() / ".cache"
    return cache / "skidbladnir" / "tools" / _SHELL / target


def _install_env(root: Path) -> dict[str, str]:
    env = {"XDG_CACHE_HOME": str(root.parents[3])}
    for key in ("SSL_CERT_FILE", "SSL_CERT_DIR"):
        if value := os.environ.get(key):
            env[key] = value
    proxy = os.environ.get("https_proxy") or os.environ.get("HTTPS_PROXY")
    if proxy:
        try:
            parsed = urlsplit(proxy)
            valid = (
                parsed.scheme in ("http", "https")
                and parsed.hostname
                and parsed.username is None
                and parsed.password is None
                and parsed.path in ("", "/")
                and not parsed.query
                and not parsed.fragment
            )
        except ValueError:
            valid = False
        if not valid:
            raise RuntimeError(
                "the preview browser download requires an unauthenticated HTTP(S) proxy"
            )
        env["https_proxy"] = proxy
        env["no_proxy"] = os.environ.get("no_proxy") or os.environ.get("NO_PROXY", "")
    return env


def _installed(binary: Path) -> bool:
    return binary.is_file() and os.access(binary, os.X_OK)


def _download(archive: Path, target: str, size: int, digest: str) -> None:
    url = f"https://storage.googleapis.com/chrome-for-testing-public/{_VERSION}/{target}/{_SHELL}-{target}.zip"

    def limit_archive() -> None:
        # Older host curl versions enforce --max-filesize only for a known Content-Length.
        resource.setrlimit(resource.RLIMIT_FSIZE, (size, size))

    try:
        transfer = subprocess.run(
            [
                "/usr/bin/curl",
                "--disable",
                "--fail",
                "--silent",
                "--proto",
                "=https",
                "--location",
                "--proto-redir",
                "=https",
                "--max-redirs",
                "3",
                "--max-filesize",
                str(size),
                "--max-time",
                str(_DOWNLOAD_SECONDS),
                "--output",
                str(archive),
                url,
            ],
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            timeout=_DOWNLOAD_SECONDS,
            preexec_fn=limit_archive,
        )
    except FileNotFoundError:
        raise RuntimeError(
            "the preview browser download requires /usr/bin/curl on this host"
        ) from None
    except subprocess.TimeoutExpired:
        raise RuntimeError("the browser download exceeded its time limit") from None
    if transfer.returncode == 28:
        raise RuntimeError("the browser download exceeded its time limit")
    if transfer.returncode != 0:
        raise RuntimeError(
            "could not download from storage.googleapis.com. Check network access and TLS trust"
        )
    with archive.open("rb") as source:
        if (
            os.fstat(source.fileno()).st_size != size
            or hashlib.file_digest(source, "sha256").hexdigest() != digest
        ):
            raise ValueError("the browser download failed its pinned size or SHA-256 check")


def _install(target: str, size: int, digest: str) -> None:
    root = _root(target)
    stage = root / f".install-{_VERSION}"
    if stage.exists():
        shutil.rmtree(stage)
    stage.mkdir(mode=0o700)
    try:
        archive = stage / "download.zip"
        _download(archive, target, size, digest)
        unpacked = stage / "browser"
        unpacked.mkdir()
        with zipfile.ZipFile(archive) as members:
            for item in members.infolist():
                parts = item.filename.removesuffix("/").split("/")
                mode = item.external_attr >> 16
                kind = stat.S_IFDIR if item.is_dir() else stat.S_IFREG
                if (
                    parts[0] != f"{_SHELL}-{target}"
                    or any(p in ("", ".", "..") for p in parts)
                    or stat.S_IFMT(mode) not in (0, kind)
                    or item.flag_bits & 1
                    or item.compress_type not in (zipfile.ZIP_STORED, zipfile.ZIP_DEFLATED)
                ):
                    raise ValueError("the browser archive contains an unexpected entry")
                path = unpacked.joinpath(*parts[1:])
                if item.is_dir():
                    path.mkdir(parents=True, exist_ok=True)
                    continue
                path.parent.mkdir(parents=True, exist_ok=True)
                with members.open(item) as source, path.open("xb") as output:
                    shutil.copyfileobj(source, output, 1 << 20)
                if perms := mode & 0o777:
                    path.chmod(perms)
        if not _installed(unpacked / _SHELL):
            raise ValueError("the browser archive did not contain its executable")
        destination = root / _VERSION
        if destination.exists():
            shutil.rmtree(destination)
        unpacked.rename(destination)
        # Another installed worker version may still use the newest previous shell.
        previous = sorted(
            (
                p
                for p in root.iterdir()
                if p != destination
                and p.is_dir()
                and re.fullmatch(r"[0-9]+(?:\.[0-9]+){3}", p.name)
            ),
            key=lambda p: tuple(map(int, p.name.split("."))),
        )
        for old in previous[:-1]:
            shutil.rmtree(old, ignore_errors=True)
    finally:
        shutil.rmtree(stage)


def _failure(result: BinaryIO, *, starting: bool) -> None:
    result.seek(0)
    record = result.read()
    if not record or starting and record[:1] == b"+":
        return
    if record[:1] != b"+":
        result.seek(0)
        result.write(b"+")  # A fresh invocation may retry after the failure was reported.
        result.flush()
    detail = record[1:].decode("utf-8", "replace")
    raise RuntimeError(f"could not install the HTML preview browser: {detail}. Try again.")


async def _attempt(root: Path, binary: Path) -> BinaryIO | None:
    state = root / ".install.result"
    with (root / ".install.lock").open("a+b") as gate:
        # This gate protects only selecting or publishing an attempt. The
        # child holds the attempt's own lock for the entire installation.
        while True:
            try:
                fcntl.flock(gate, fcntl.LOCK_EX | fcntl.LOCK_NB)
                break
            except BlockingIOError:
                await asyncio.sleep(0.02)
        if _installed(binary):
            return None
        if state.exists():
            with state.open("r+b") as prior:
                try:
                    fcntl.flock(prior, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except BlockingIOError:
                    return state.open("r+b")
                _failure(prior, starting=True)
        env = _install_env(root)
        # Selection is gated. Existing callers retain the previous attempt's inode.
        state.unlink(missing_ok=True)
        with state.open("x+b") as new:
            fcntl.flock(new, fcntl.LOCK_EX)
            # The child inherits the locked description and outlives a disconnected caller.
            child = subprocess.Popen(
                [sys.executable, "-I", "-B", __file__, str(new.fileno())],
                pass_fds=(new.fileno(),),
                start_new_session=True,
                cwd=root,
                env=env,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            # An asyncio subprocess transport can kill its child during loop teardown.
            # Reap it if this worker stays alive; an exited caller leaves it independent.
            threading.Thread(target=child.wait, daemon=True).start()
            return state.open("r+b")


async def executable(acquire: bool) -> Path | None:
    """Look up the installed browser, or explicitly start/join a bounded-wait install."""
    host = (platform.system(), platform.machine())
    release = _ARCHIVES.get(host)
    if release is None:
        if acquire:
            raise RuntimeError(f"the HTML preview browser is unavailable for {'-'.join(host)}")
        return None
    target, size, _ = release
    root = _root(target)
    binary = root / _VERSION / _SHELL
    if _installed(binary):
        return binary
    if not acquire:
        return None
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    attempt = await _attempt(root, binary)
    if attempt is None:
        return binary
    deadline = time.monotonic() + _WAIT_SECONDS
    with attempt:
        while True:
            try:
                fcntl.flock(attempt, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                pass
            else:
                _failure(attempt, starting=False)
                if not _installed(binary):
                    raise RuntimeError("the HTML preview browser installation stopped. Try again.")
                return binary
            if time.monotonic() >= deadline:
                archive = root / f".install-{_VERSION}" / "download.zip"
                try:
                    downloaded = archive.stat().st_size
                except FileNotFoundError:
                    downloaded = 0
                phase = (
                    "unpacking"
                    if downloaded == size
                    else f"{downloaded // 1_000_000} of {size // 1_000_000} MB downloaded"
                )
                raise RuntimeError(
                    f"installing the HTML preview browser ({phase}). Try again in a minute."
                )
            await asyncio.sleep(0.2)


if __name__ == "__main__":
    with os.fdopen(int(sys.argv[1]), "wb") as witness:
        try:
            _install(*_ARCHIVES[(platform.system(), platform.machine())])
        except (ValueError, RuntimeError) as error:
            witness.write(b"!" + str(error).encode("utf-8", "replace")[:4096])
            sys.exit(1)
        except (OSError, zipfile.BadZipFile):
            witness.write(
                b"!could not save or unpack the browser. Check free disk space and cache permissions"
            )
            sys.exit(1)
