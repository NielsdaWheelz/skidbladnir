"""Contained atomic file writes for the currently bound managed workspace."""

from __future__ import annotations

import fcntl
import hashlib
import os
import stat
import unicodedata
from codecs import BOM_UTF8
from contextlib import ExitStack, suppress
from pathlib import Path
from typing import TYPE_CHECKING, Any
from uuid import uuid4

if TYPE_CHECKING:
    from .worker import Worker

_DIRECTORY = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW


def workspace(worker: Worker) -> Path | None:
    cwd = worker.provider.review_workspace
    if (
        not cwd
        or not worker.provider.connected
        or worker.retiring
        or worker.closed.is_set()
        or not worker.can_receive
    ):
        return None
    try:
        root = Path(cwd).resolve(strict=True)
    except (OSError, RuntimeError):
        return None
    if str(root) != worker.conversation.scope.get("cwd") or not os.access(root, os.W_OK | os.X_OK):
        return None
    return root


def _git_name(part: str) -> bool:
    return part.split(":", 1)[0].rstrip(". ").casefold() in (".git", "git~1")


def _git_directory(path: Path) -> bool:
    return (path / "HEAD").exists() and (
        (path / "commondir").exists() or (path / "objects").is_dir() and (path / "refs").is_dir()
    )


def _destination(root: Path, path: str) -> tuple[str, ...]:
    parts = path.split("/")
    name_limit = os.pathconf(root, "PC_NAME_MAX")
    if any(
        part in ("", ".", "..") or (name_limit > 0 and len(os.fsencode(part)) > name_limit)
        for part in parts
    ):
        raise ValueError("invalid workspace path")
    current = root
    for i, part in enumerate(parts):
        current /= part
        try:
            mode = current.lstat().st_mode
        except FileNotFoundError:
            current = current.joinpath(*parts[i + 1 :])
            break
        if stat.S_ISLNK(mode):
            try:
                current = current.resolve(strict=True)
            except RuntimeError as error:
                raise ValueError("symlink loop") from error
            if not current.is_relative_to(root):
                raise ValueError("outside workspace")
    for candidate in (root / path, current):
        if any(_git_name(part) for part in candidate.parts) or any(
            _git_directory(parent) for parent in candidate.parents
        ):
            raise ValueError("git metadata")
    if current == root:
        raise ValueError("destination is the workspace")
    return current.relative_to(root).parts


def valid_path(path: Any) -> bool:
    return (
        isinstance(path, str)
        and not any(unicodedata.category(char) in {"Cc", "Cs"} for char in path)
        and 0 < len(path.encode()) <= 4096
    )


def replace(root: Path, path: str, data: bytes) -> str | None:
    """Return the installed byte digest, or None when directory sync was unconfirmed."""
    parts = _destination(root, path)
    directory = os.open(root, _DIRECTORY)
    try:
        for segment in parts[:-1]:
            try:
                child = os.open(segment, _DIRECTORY, dir_fd=directory)
            except FileNotFoundError:
                try:
                    os.mkdir(segment, mode=0o755, dir_fd=directory)
                except FileExistsError:
                    pass
                else:
                    os.fsync(directory)
                child = os.open(segment, _DIRECTORY, dir_fd=directory)
            os.close(directory)
            directory = child
        name = parts[-1]
        try:
            info = os.stat(name, dir_fd=directory, follow_symlinks=False)
        except FileNotFoundError:
            info = None
        with ExitStack() as files:
            if info is not None:
                if not stat.S_ISREG(info.st_mode):
                    raise ValueError("destination is not a regular file")
                flags = os.O_NOFOLLOW | os.O_NONBLOCK
                old = os.open(name, os.O_WRONLY | flags, dir_fd=directory)
                files.callback(os.close, old)
                fcntl.flock(old, fcntl.LOCK_EX | fcntl.LOCK_NB)
                info = os.fstat(old)
                if not data.startswith(BOM_UTF8):
                    # Existing plan exports also support write-only destinations.
                    with suppress(OSError):
                        probe = os.open(name, os.O_RDONLY | flags, dir_fd=directory)
                        with os.fdopen(probe, "rb") as source:
                            if source.read(len(BOM_UTF8)) == BOM_UTF8:
                                data = BOM_UTF8 + data
            temp = ".skid-" + str(uuid4())
            fd = os.open(
                temp,
                os.O_CREAT | os.O_EXCL | os.O_WRONLY,
                0o666 if info is None else 0o600,
                dir_fd=directory,
            )
            try:
                with os.fdopen(fd, "wb") as out:
                    if info is not None:
                        os.fchmod(out.fileno(), info.st_mode & 0o777)
                    out.write(data)
                    out.flush()
                    os.fsync(out.fileno())
                # The held directory can move even when its original name still resolves.
                if _destination(root, path) != parts or not os.path.samestat(
                    os.fstat(directory), root.joinpath(*parts[:-1]).stat(follow_symlinks=False)
                ):
                    raise ValueError("workspace directory changed")
                os.replace(temp, name, src_dir_fd=directory, dst_dir_fd=directory)
            finally:
                with suppress(FileNotFoundError):
                    os.unlink(temp, dir_fd=directory)
        try:
            os.fsync(directory)
        except OSError:
            return None
        return hashlib.sha256(data).hexdigest()
    finally:
        os.close(directory)
