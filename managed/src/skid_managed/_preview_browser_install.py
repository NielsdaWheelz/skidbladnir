"""Acquire the pinned Chrome for Testing shell when an HTML snapshot needs it."""

from __future__ import annotations

import asyncio
import fcntl
import hashlib
import os
import platform
import shutil
import stat
import subprocess
import sys
import time
import zipfile
from pathlib import Path
from urllib.error import URLError
from urllib.parse import urlsplit
from urllib.request import urlopen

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
    hashed = hashlib.sha256()
    total = 0
    deadline = time.monotonic() + 15 * 60
    try:
        with urlopen(url, timeout=30) as response, archive.open("xb") as output:
            length = response.headers.get("Content-Length")
            if length is not None and length != str(size):
                raise ValueError("the download size differs from the pinned release")
            while chunk := response.read(1 << 20):
                total += len(chunk)
                if total > size:
                    raise ValueError("the download exceeds the pinned size")
                if time.monotonic() > deadline:
                    raise TimeoutError("browser download exceeded 15 minutes")
                hashed.update(chunk)
                output.write(chunk)
    except (URLError, TimeoutError, ConnectionError) as error:
        raise RuntimeError(
            "could not download from storage.googleapis.com; check network access and TLS trust"
        ) from error
    if total != size or hashed.hexdigest() != digest:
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
    finally:
        shutil.rmtree(stage)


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
    guard = root / ".install.lock"
    with guard.open("a+b") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            pass
        else:
            if _installed(binary):
                return binary
            lock.truncate(0)
            # The installer inherits the locked file description. It survives the
            # short-lived provider command, including a timeout or disconnected caller.
            await asyncio.create_subprocess_exec(
                sys.executable,
                "-I",
                "-B",
                __file__,
                str(lock.fileno()),
                pass_fds=(lock.fileno(),),
                start_new_session=True,
                cwd=root,
                env=_install_env(root),
                stdin=subprocess.DEVNULL,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
    deadline = time.monotonic() + _WAIT_SECONDS
    with guard.open("rb") as lock:
        while not _installed(binary):
            try:
                fcntl.flock(lock, fcntl.LOCK_SH | fcntl.LOCK_NB)
            except BlockingIOError:
                pass
            else:
                if _installed(binary):
                    break
                detail = lock.read().decode("utf-8", "replace") or "the installation stopped"
                raise RuntimeError(
                    f"could not install the HTML preview browser: {detail}. Try again."
                )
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
    return binary


if __name__ == "__main__":
    with os.fdopen(int(sys.argv[1]), "wb") as witness:
        try:
            _install(*_ARCHIVES[(platform.system(), platform.machine())])
        except (ValueError, RuntimeError) as error:
            witness.write(str(error).encode("utf-8", "replace")[:4096])
            sys.exit(1)
        except (OSError, zipfile.BadZipFile):
            witness.write(
                b"could not save or unpack the browser. Check free disk space and cache permissions"
            )
            sys.exit(1)
