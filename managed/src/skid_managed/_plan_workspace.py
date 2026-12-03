"""Save one retained proposed plan in the workspace of its current writer."""

from __future__ import annotations

import errno
import os
import sqlite3
import stat
import unicodedata
from codecs import BOM_UTF8
from contextlib import suppress
from pathlib import Path
from typing import TYPE_CHECKING, Any
from uuid import uuid4

from ._proposed_plan import export_plan

if TYPE_CHECKING:
    from .worker import Worker

OPERATION = "plan.save"
_DIRECTORY = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW


def workspace(worker: Worker) -> Path | None:
    cwd = worker.provider.review_workspace
    if (
        not cwd
        or not worker.provider.connected
        or worker.retiring
        or worker.closed.is_set()
        or not worker.can_receive
        or worker.view.history is None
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


def _replace(root: Path, path: str, data: bytes) -> bool:
    # Resolve existing links, then open only their checked in-tree destination below the root.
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
            mode = os.stat(name, dir_fd=directory, follow_symlinks=False).st_mode
        except FileNotFoundError:
            mode = None
        if mode is not None:
            if not stat.S_ISREG(mode):
                raise ValueError("destination is not a regular file")
            # Check write authority on the file itself. T3's BOM probe is best effort.
            flags = os.O_NOFOLLOW | os.O_NONBLOCK
            os.close(os.open(name, os.O_WRONLY | flags, dir_fd=directory))
            if not data.startswith(BOM_UTF8):
                with suppress(OSError):
                    old = os.open(name, os.O_RDONLY | flags, dir_fd=directory)
                    with os.fdopen(old, "rb") as source:
                        if source.read(len(BOM_UTF8)) == BOM_UTF8:
                            data = BOM_UTF8 + data
        temp = ".plan-" + str(uuid4())
        fd = os.open(
            temp,
            os.O_CREAT | os.O_EXCL | os.O_WRONLY,
            0o666 if mode is None else 0o600,
            dir_fd=directory,
        )
        try:
            with os.fdopen(fd, "wb") as out:
                if mode is not None:
                    os.fchmod(out.fileno(), mode & 0o777)
                out.write(data)
                out.flush()
                os.fsync(out.fileno())
            os.replace(temp, name, src_dir_fd=directory, dst_dir_fd=directory)
        finally:
            try:
                os.unlink(temp, dir_fd=directory)
            except FileNotFoundError:
                pass
        try:
            os.fsync(directory)
        except OSError:
            return False
        return True
    finally:
        os.close(directory)


def save(worker: Worker, request: dict[str, Any], entry: dict[str, Any]) -> None:
    action = request["action_id"]
    args = request.get("arguments", {})
    detail, path = args.get("detail"), args.get("path")
    if (
        request.get("target_id")
        or args.keys() != {"detail", "path"}
        or not isinstance(detail, dict)
        or detail.keys() != {"sourceThreadId", "sourceItemId", "revision"}
        or not all(isinstance(value, str) and value for value in detail.values())
        or not isinstance(path, str)
        or any(unicodedata.category(c) in {"Cc", "Cs"} for c in path)
        or not 0 < len(path.encode()) <= 4096
    ):
        worker.inputs.settle(action, "invalid", reason="invalid_arguments")
        return
    root = workspace(worker)
    if root is None or worker.view.history is None:
        worker.inputs.settle(action, "refused", reason="workspace_unavailable")
        return
    try:
        block = worker.view.history.item_detail(detail)
        if block is None:
            raise ValueError("missing plan")
        _, markdown = export_plan(block, detail)
    except (ValueError, sqlite3.Error):
        worker.inputs.settle(action, "refused", reason="selected_plan_unavailable")
        return
    try:
        durable = _replace(root, path, markdown.encode())
    except ValueError:
        worker.inputs.settle(action, "invalid", reason="invalid_workspace_path")
    except OSError as error:
        worker.inputs.settle(
            action,
            "failed",
            reason=(
                "workspace_path_unavailable"
                if error.errno in (errno.EACCES, errno.ELOOP, errno.ENOTDIR)
                else "workspace_write_failed"
            ),
        )
    else:
        if durable:
            entry["native_id"] = path
            worker.inputs.settle(action, "applied")
        else:
            worker.inputs.settle(action, "unknown", reason="workspace_save_unconfirmed")
