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

MARKDOWN_SAVE = "workspace.markdown.save"
_TEXT_LIMIT = 1 << 20
MARKDOWN_WIRE_LIMIT = 6 * _TEXT_LIMIT + 65536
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


class SourceUnavailable(ValueError):
    """The selected original can no longer authorize this replacement."""


def _version(info: os.stat_result) -> tuple[int, ...]:
    return (info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns, info.st_ctime_ns)


def _original_bom(fd: int, revision: str) -> bool:
    """Check the complete selected textual source before admitting an edit."""
    if os.fstat(fd).st_size > _TEXT_LIMIT:
        raise SourceUnavailable("source_not_editable")
    with os.fdopen(fd, "rb", closefd=False) as source:
        original = source.read(_TEXT_LIMIT + 1)
    if len(original) > _TEXT_LIMIT or b"\0" in original:
        raise SourceUnavailable("source_not_editable")
    try:
        original.decode("utf-8")
    except UnicodeDecodeError as error:
        raise SourceUnavailable("source_not_editable") from error
    if hashlib.sha256(original).hexdigest() != revision:
        raise SourceUnavailable("source_changed")
    return original.startswith(BOM_UTF8)


def replace(root: Path, path: str, data: bytes, *, revision: str | None = None) -> str | None:
    """Return the installed byte digest, or None when directory sync was unconfirmed."""
    parts = _destination(root, path)
    directory = os.open(root, _DIRECTORY)
    try:
        for segment in parts[:-1]:
            try:
                child = os.open(segment, _DIRECTORY, dir_fd=directory)
            except FileNotFoundError:
                if revision is not None:
                    raise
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
            if revision is not None:
                raise
            info = None
        with ExitStack() as files:
            if info is not None:
                if not stat.S_ISREG(info.st_mode):
                    raise ValueError("destination is not a regular file")
                flags = os.O_NOFOLLOW | os.O_NONBLOCK
                old = os.open(
                    name,
                    (os.O_RDWR if revision is not None else os.O_WRONLY) | flags,
                    dir_fd=directory,
                )
                files.callback(os.close, old)
                fcntl.flock(old, fcntl.LOCK_EX | fcntl.LOCK_NB)
                info = os.fstat(old)
                if revision is not None:
                    if _original_bom(old, revision) and not data.startswith(BOM_UTF8):
                        data = BOM_UTF8 + data
                elif not data.startswith(BOM_UTF8):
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
                    raise SourceUnavailable("source_changed")
                if revision is not None and info is not None:
                    current = os.stat(name, dir_fd=directory, follow_symlinks=False)
                    if _version(current) != _version(info):
                        raise SourceUnavailable("source_changed")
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


def save_markdown(worker: Worker, request: dict[str, Any], entry: dict[str, Any]) -> None:
    action = request["action_id"]
    args = request.get("arguments")
    if (
        request.get("target_id")
        or not isinstance(args, dict)
        or args.keys() != {"workspace", "path", "revision", "contents"}
        or not all(isinstance(value, str) for value in args.values())
        or not valid_path(args["path"])
        or not args["path"].lower().endswith((".md", ".mdx", ".markdown", ".mdown", ".mkd"))
        or len(args["revision"]) != 64
        or any(c not in "0123456789abcdef" for c in args["revision"])
        or "\0" in args["contents"]
    ):
        worker.inputs.settle(action, "invalid", reason="invalid_arguments")
        return
    root = workspace(worker)
    if root is None or args["workspace"] != worker.provider.review_workspace:
        worker.inputs.settle(action, "refused", reason="workspace_unavailable")
        return
    try:
        digest = replace(root, args["path"], args["contents"].encode(), revision=args["revision"])
    except SourceUnavailable as error:
        worker.inputs.settle(action, "refused", reason=str(error))
    except ValueError:
        worker.inputs.settle(action, "invalid", reason="invalid_workspace_edit")
    except (FileNotFoundError, PermissionError, BlockingIOError, NotADirectoryError):
        worker.inputs.settle(action, "refused", reason="workspace_path_unavailable")
    except OSError:
        worker.inputs.settle(action, "failed", reason="workspace_write_failed")
    else:
        if digest is None:
            worker.inputs.settle(action, "unknown", reason="workspace_save_unconfirmed")
        else:
            entry["native_id"] = digest
            worker.inputs.settle(action, "applied")
