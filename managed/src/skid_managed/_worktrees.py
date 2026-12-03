"""Git checkouts created by a Skid session, shared by both providers."""

from __future__ import annotations

import argparse
import asyncio
import fcntl
import json
import os
import re
import socket
import subprocess
import sys
from datetime import UTC, datetime
from hashlib import sha256
from pathlib import Path
from typing import Any
from uuid import UUID

from ._worker_review import replace_file
from .errors import LaunchRefused


def _git(cwd: Path, *args: str, lease: int | None = None) -> str:
    # All paths belong to the selected checkout, even when the host was
    # started by a git hook with its repository exported in the environment.
    env = os.environ.copy()
    for name in (
        "GIT_DIR",
        "GIT_COMMON_DIR",
        "GIT_WORK_TREE",
        "GIT_INDEX_FILE",
        "GIT_OBJECT_DIRECTORY",
        "GIT_ALTERNATE_OBJECT_DIRECTORIES",
        "GIT_NAMESPACE",
    ):
        env.pop(name, None)
    result = subprocess.run(
        ["git", "-c", "core.hooksPath=/dev/null", "-C", str(cwd), *args],
        env=env,
        stdin=subprocess.DEVNULL,
        capture_output=True,
        text=True,
        check=True,
        pass_fds=() if lease is None else (lease,),
    )
    return result.stdout.removesuffix("\n")


def _record(results: Path, socket_name: str, launch_id: str) -> Path:
    if str(UUID(launch_id)) != launch_id or not re.fullmatch(r"[A-Za-z0-9_-]+", socket_name):
        raise ValueError("invalid worktree launch")
    return results / "checkouts" / f"{launch_id}.json"


def _stamp(root: Path) -> str:
    tree, link = root.stat(), (root / ".git").lstat()
    return f"{tree.st_dev:x}:{tree.st_ino:x}:{link.st_dev:x}:{link.st_ino:x}"


def _prepare(results, socket_name, launch_id, source_cwd, fork_from, provider, account):
    record = _record(results, socket_name, launch_id)
    record.parent.mkdir(mode=0o700, exist_ok=True)
    source = source_cwd.resolve(strict=True)
    repo = Path(_git(source, "rev-parse", "--show-toplevel")).resolve(strict=True)
    common = _git(repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
    root = (results.parent / "worktrees" / repo.name / launch_id).resolve()
    cwd = root / source.relative_to(repo)
    branch = "skid/" + launch_id
    identity = {
        "launchId": launch_id,
        "socket": socket_name,
        "source": str(source),
        "common": common,
        "root": str(root),
        "cwd": str(cwd),
        "forkFrom": fork_from,
        "provider": provider,
        "account": account,
    }
    with (results / "worktree-operations.lock").open("a+b") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if record.exists():
            row = json.loads(record.read_bytes())
            if any(row.get(k) != v for k, v in identity.items()):
                raise LaunchRefused("worktree_selection_changed")
            if row["state"] == "removed":
                raise LaunchRefused("worktree_removed")
        else:
            if root.exists():
                raise LaunchRefused("worktree_selection_changed")
            base = _git(source, "rev-parse", "--verify", "HEAD^{commit}")
            row = {**identity, "state": "allocating", "base": base}
            replace_file(record, json.dumps(row).encode())
        if not root.exists():
            if row["state"] != "allocating":
                raise LaunchRefused("worktree_unavailable")
            root.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
            _git(
                repo,
                "worktree",
                "add",
                "-b",
                branch,
                "--",
                str(root),
                row["base"],
                lease=lock.fileno(),
            )
        if (
            not cwd.is_dir()
            or not (root / ".git").is_file()
            or _git(root, "rev-parse", "--path-format=absolute", "--git-common-dir") != common
            or Path(_git(root, "rev-parse", "--show-toplevel")).resolve() != root
        ):
            raise LaunchRefused("worktree_selection_changed")
        stamp = _stamp(root)
        if row["state"] == "allocating":
            if (
                _git(root, "symbolic-ref", "--short", "HEAD") != branch
                or _git(root, "rev-parse", "HEAD") != row["base"]
            ):
                raise LaunchRefused("worktree_selection_changed")
            row.update(state="allocated", registration=stamp)
            replace_file(record, json.dumps(row).encode())
        elif row["registration"] != stamp:
            raise LaunchRefused("worktree_selection_changed")
    return cwd


async def prepare(
    results: Path,
    socket_name: str,
    launch_id: str,
    source_cwd: Path,
    /,
    *,
    fork_from: str = "",
    provider: str,
    account: str,
) -> Path:
    try:
        return await asyncio.to_thread(
            _prepare, results, socket_name, launch_id, source_cwd, fork_from, provider, account
        )
    except (OSError, subprocess.CalledProcessError, ValueError) as error:
        raise LaunchRefused("worktree_setup_required") from error


def bind(
    results: Path,
    socket_name: str,
    launch_id: str,
    checkout: Path,
    app_thread: str,
    native_thread: str,
) -> None:
    path = _record(results, socket_name, launch_id)
    with (results / "worktree-operations.lock").open("a+b") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        row = json.loads(path.read_bytes())
        if (
            row["state"] == "bound"
            and row["thread"] == app_thread
            and row["nativeThread"] != native_thread
        ):
            from ._app_history import AppHistory

            replacements, _ = AppHistory.context_visits(results, app_thread)
            if replacements.get(row["nativeThread"]) != native_thread:
                raise LaunchRefused("worktree_selection_changed")
        if (
            row["socket"] != socket_name
            or row["cwd"] != str(checkout)
            or _stamp(Path(row["root"])) != row["registration"]
            or row["state"] not in ("allocated", "bound")
            or row["state"] == "bound"
            and row["thread"] != app_thread
        ):
            raise LaunchRefused("worktree_selection_changed")
        if row["state"] == "allocated" or row["nativeThread"] != native_thread:
            row.update(state="bound", thread=app_thread, nativeThread=native_thread)
            replace_file(path, json.dumps(row).encode())


def _records(results: Path, provider: str, account: str, source: Path):
    common = _git(source, "rev-parse", "--path-format=absolute", "--git-common-dir")
    for path in (results / "checkouts").glob("*.json"):
        record = json.loads(path.read_bytes())
        if (record["provider"], record["account"], record["common"]) == (provider, account, common):
            yield path, record


def browse(results: Path, provider: str, account: str, source: Path, after: str) -> dict:
    rows = []
    for path, r in _records(results, provider, account, source):
        root = Path(r["root"])
        if r["state"] == "removed" or r["root"] <= after:
            continue
        try:
            if not r.get("registration") or _stamp(root) != r["registration"]:
                continue
            head = _git(root, "rev-parse", "--verify", "HEAD")
        except (FileNotFoundError, subprocess.CalledProcessError):
            continue
        item: dict[str, Any] = {"root": str(root), "head": head, "state": "unavailable"}
        if r["state"] == "bound":
            item.update(
                state="resumable",
                owner={
                    "conversation": {
                        "provider": provider.title(),
                        "account": account,
                        "thread": r["thread"],
                    },
                    "cwd": r["cwd"],
                    "project": root.parent.name,
                    "archived": False,
                    "updatedAt": datetime.fromtimestamp(path.stat().st_mtime, UTC).isoformat(),
                },
            )
        if r["state"] == "bound" and not source.is_relative_to(root):
            item["registration"] = r["registration"]
        rows.append(item)
    rows.sort(key=lambda item: item["root"])
    return {
        "account": account,
        "cwd": str(source),
        "worktrees": rows[:24],
        "next": rows[23]["root"] if len(rows) > 24 else "",
    }


def _remove(results, source, options):
    root = Path(options.worktree_root)
    for candidate, row in _records(results, options.provider, options.expected_account, source):
        if row["root"] == str(root) and row.get("registration") == options.registration:
            path = candidate
            break
    else:
        return {"state": "refused", "reason": "selection_changed"}
    if options.observe:
        registered = _git(source, "worktree", "list", "--porcelain", "-z").split("\0")
        if root.exists() or root.is_symlink() or "worktree " + str(root) in registered:
            return {"state": "unknown"}
        return {"state": "observed"}
    if (
        not options.confirm
        or not options.check_holders
        or source.is_relative_to(root)
        or not os.path.samestat(os.fstat(3), (results / "worktree-operations.lock").stat())
        or options.worktree_lock != results / "worktree-operations.lock"
        or row["state"] != "bound"
        or row.get("thread", "") != options.thread
        or _stamp(root) != options.registration
        or _git(root, "rev-parse", "--verify", "HEAD") != options.revision
        or _git(root, "rev-parse", "--path-format=absolute", "--git-common-dir") != row["common"]
    ):
        return {"state": "refused", "reason": "selection_changed"}
    fcntl.flock(3, fcntl.LOCK_EX | fcntl.LOCK_NB)
    if _git(root, "status", "--porcelain", "--untracked-files=all", "--ignored") or not _git(
        root, "for-each-ref", "--contains=HEAD", "--format=%(refname)", "refs/heads/"
    ):
        return {"state": "retained", "reason": "checkout_retained"}
    with socket.socket(fileno=4) as gate:
        gate.sendall(b"?")
        if gate.recv(1) != b"Y":
            return {"state": "refused", "reason": "writer_unconfirmed"}
    _git(source, "worktree", "remove", "--", str(root), lease=3)
    row["state"] = "removed"
    replace_file(path, json.dumps(row).encode())
    return {"state": "applied"}


def main(args: list[str]) -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("results", type=Path)
    parser.add_argument("provider", choices=("codex", "claude"))
    parser.add_argument("--expected-account", required=True)
    parser.add_argument("--account-home", type=Path, required=True)
    parser.add_argument("--cwd", type=Path, required=True)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--worktrees", action="store_true")
    action.add_argument("--operation", choices=("worktree.remove",))
    parser.add_argument("--after", default="")
    parser.add_argument("--revision")
    parser.add_argument("--thread", default="")
    parser.add_argument("--registration")
    parser.add_argument("--worktree-root")
    parser.add_argument("--worktree-lock", type=Path)
    parser.add_argument("--check-holders", action="store_true")
    parser.add_argument("--observe", action="store_true")
    parser.add_argument("--confirm", action="store_true")
    options = parser.parse_args(args)
    try:
        home = options.account_home.resolve(strict=True)
        account = sha256((options.provider.title() + "\0" + str(home)).encode()).hexdigest()
        if account != options.expected_account or options.cwd.resolve(strict=True) != options.cwd:
            raise ValueError("changed account or workspace")
        if options.worktrees:
            result = browse(options.results, options.provider, account, options.cwd, options.after)
        else:
            if (
                options.observe == options.confirm
                or not options.worktree_root
                or not options.registration
            ):
                raise ValueError("invalid removal")
            result = _remove(options.results, options.cwd, options)
        print(json.dumps(result))
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        print("checkout request could not be verified", file=sys.stderr)
        raise SystemExit(1) from error
