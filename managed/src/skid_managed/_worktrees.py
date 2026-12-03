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

from . import _worktree_layout as layout
from ._worker_review import replace_file
from ._worktree_layout import git as _git
from .errors import LaunchRefused


def _record(results: Path, socket_name: str, launch_id: str) -> Path:
    if str(UUID(launch_id)) != launch_id or not re.fullmatch(r"[A-Za-z0-9_-]+", socket_name):
        raise ValueError("invalid worktree launch")
    return results / "checkouts" / f"{launch_id}.json"


def _prepare(
    results,
    socket_name,
    launch_id,
    source_cwd,
    fork_from,
    provider,
    account,
    repositories,
    branch,
    base_ref,
    start_from_origin,
    tracked_roots,
    require_current_branch,
    require_git_project,
):
    record = _record(results, socket_name, launch_id)
    record.parent.mkdir(mode=0o700, exist_ok=True)
    source = source_cwd.resolve(strict=True)
    if require_git_project and (not base_ref or not layout.project_head(source)):
        raise LaunchRefused("git_project_required")
    identity = dict(
        launchId=launch_id,
        socket=socket_name,
        source=str(source),
        forkFrom=fork_from,
        provider=provider,
        account=account,
    )
    choices = dict(
        selection=None if repositories is None else list(map(str, repositories)),
        requestedBranch=branch,
        baseRef=base_ref,
        startFromOrigin=True if start_from_origin is None else start_from_origin,
        trackedRoots=list(map(str, tracked_roots)),
    )
    with (results / "worktree-operations.lock").open("a+b") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if record.exists():
            row = json.loads(record.read_bytes())
            if any(row.get(k) != v for k, v in identity.items()) or any(
                row.get(k, [] if k == "trackedRoots" else False if k == "startFromOrigin" else None)
                != v
                for k, v in choices.items()
                if k != "startFromOrigin" or start_from_origin is not None
            ):
                raise LaunchRefused("worktree_selection_changed")
            if row["state"] == "removed":
                raise LaunchRefused("worktree_removed")
        else:
            plan = layout.plan(
                results,
                source,
                repositories,
                branch or "skid/" + launch_id,
                base_ref,
                choices["startFromOrigin"],
                launch_id,
                tracked_roots,
                require_current_branch,
            )
            if os.path.lexists(plan["root"]):
                raise LaunchRefused("worktree_selection_changed")
            row = {**identity, **choices, **plan, "state": "allocating"}
            replace_file(record, json.dumps(row).encode())
        cwd = Path(row["cwd"])
        if row["state"] != "allocating":
            layout.revision(row)
            if not cwd.is_dir():
                raise LaunchRefused("worktree_unavailable")
            return cwd
        active_branch = row.get("branch", "skid/" + launch_id)
        try:
            if "repositories" in row and not (Path(row["project"]) / ".git").exists():
                layout.link_plain(
                    Path(row["project"]), Path(row["projectPath"]), set(map(Path, row["tracked"]))
                )
            for member in layout.members(row):
                root = Path(member["root"])
                if root.resolve() != root:
                    raise LaunchRefused("worktree_selection_changed")
                create = not root.exists() or (root.is_dir() and not any(root.iterdir()))
                if create:
                    root.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
                    _git(
                        Path(member["source"]),
                        "worktree",
                        "add",
                        "-b",
                        active_branch,
                        "--",
                        str(root),
                        member["base"],
                        lease=lock.fileno(),
                    )
                member["registration"] = layout.verify_member(
                    member, active_branch, adopting=not create and not member.get("registration")
                )
                layout.initialize_submodules(root, lock.fileno())
                replace_file(record, json.dumps(row).encode())
            if not cwd.is_dir():
                raise LaunchRefused("worktree_unavailable")
            row.update(state="allocated", registration=layout.registration(row))
            replace_file(record, json.dumps(row).encode())
            return cwd
        except (LaunchRefused, OSError, subprocess.CalledProcessError):
            # Only the generated checkouts in our recorded plan can be rolled back.
            if "repositories" in row:
                discard_locked(record, row, lock.fileno())
            raise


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
    repositories=None,
    branch=None,
    base_ref=None,
    start_from_origin=None,
    tracked_roots=(),
    require_current_branch=False,
    require_git_project=False,
) -> Path:
    try:
        return await asyncio.to_thread(
            _prepare,
            results,
            socket_name,
            launch_id,
            source_cwd,
            fork_from,
            provider,
            account,
            repositories,
            branch,
            base_ref,
            start_from_origin,
            tracked_roots,
            require_current_branch,
            require_git_project,
        )
    except (OSError, subprocess.CalledProcessError, ValueError) as error:
        raise LaunchRefused("worktree_setup_required") from error


def external_roots(results, socket_name, launch_id, *, check_trust=False):
    row = json.loads(_record(results, socket_name, launch_id).read_bytes())
    layout.revision(row)
    return _external_roots(row, check_trust=check_trust)


def _external_roots(row, *, check_trust=False):
    cwd = Path(row["cwd"])
    if check_trust:
        from ._claude_trust import workspace_trusted

        if not all(
            workspace_trusted(path)
            for path in {cwd, *(Path(m["root"]) for m in layout.members(row))}
        ):
            raise LaunchRefused("workspace_trust_required")
    return [
        p
        for m in layout.members(row)
        if not (p := Path(m["root"])).is_relative_to(cwd) and not cwd.is_relative_to(p)
    ]


def _attached_row(results, app_thread, cwd):
    for path in (results / "checkouts").glob("*.json"):
        row = json.loads(path.read_bytes())
        if row.get("thread") == app_thread and row["state"] == "bound" and row["cwd"] == str(cwd):
            layout.revision(row)
            return row
    return None


def attached_roots(results, app_thread, cwd, *, check_trust=False):
    row = _attached_row(results, app_thread, cwd)
    return _external_roots(row, check_trust=check_trust) if row else []


def attachment(results, app_thread, cwd):
    row = _attached_row(results, app_thread, cwd)
    if row:
        repo = next(
            (Path(m["root"]) for m in layout.members(row) if cwd.is_relative_to(m["root"])), None
        )
        branch = (
            _git(repo, "symbolic-ref", "--short", "HEAD")
            if repo
            else row.get("branch", "skid/" + row["launchId"])
        )
        return dict(
            launchId=row["launchId"],
            projectWorkspaceRoot=row.get("project", row["source"]),
            branch=branch,
            worktreePath=row["cwd"],
        )
    return None


def discard_locked(record, row, lease):
    if row["state"] not in ("allocating", "allocated"):
        return row["state"] == "removed"
    try:
        if not layout.removable(row, allocating=True):
            return False
        layout.remove(row, lease)
        # A failed preflight never handed these newly created branches to a
        # conversation. Remove only a still-unclaimed ref at its original tip.
        for m in layout.members(row):
            if m.get("registration"):
                source, ref = (
                    Path(m["source"]),
                    "refs/heads/" + row.get("branch", "skid/" + row["launchId"]),
                )
                registrations = _git(source, "worktree", "list", "--porcelain", "-z").split("\0")
                if "branch " + ref not in registrations:
                    _git(source, "update-ref", "-d", ref, m["base"], lease=lease)
    except (OSError, LaunchRefused, subprocess.CalledProcessError):
        return False
    # Retain a tombstone even if allocation failed before it could obtain a stamp.
    row["state"] = "removed"
    replace_file(record, json.dumps(row).encode())
    return True


def discard(results, socket_name, launch_id):
    record = _record(results, socket_name, launch_id)
    with (results / "worktree-operations.lock").open("a+b") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if not record.exists():
            return True
        row = json.loads(record.read_bytes())
        return row["socket"] == socket_name and discard_locked(record, row, lock.fileno())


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
        if row["state"] == "allocated":
            layout.revision(row)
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
            or layout.registration(row) != row["registration"]
            or row["state"] not in ("allocated", "bound")
            or row["state"] == "bound"
            and row["thread"] != app_thread
        ):
            raise LaunchRefused("worktree_selection_changed")
        if row["state"] == "allocated" or row["nativeThread"] != native_thread:
            row.update(state="bound", thread=app_thread, nativeThread=native_thread)
            replace_file(path, json.dumps(row).encode())


def _records(results: Path, provider: str, account: str, source: Path):
    common = layout.optional_git(source, "rev-parse", "--path-format=absolute", "--git-common-dir")
    for path in (results / "checkouts").glob("*.json"):
        record = json.loads(path.read_bytes())
        if (record["provider"], record["account"]) != (provider, account):
            continue
        if str(source) in (record["source"], record.get("project"), record["cwd"]) or (
            common and any(m["common"] == common for m in layout.members(record))
        ):
            yield path, record


def browse(results: Path, provider: str, account: str, source: Path, after: str) -> dict:
    rows = []
    for path, r in _records(results, provider, account, source):
        root = Path(r["root"])
        if r["state"] == "removed" or r["root"] <= after:
            continue
        try:
            if not r.get("registration"):
                continue
            head = layout.revision(r)
        except (FileNotFoundError, LaunchRefused, subprocess.CalledProcessError):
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
                    "project": Path(r.get("project", root.parent)).name,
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
        if (
            root.exists()
            or root.is_symlink()
            or any(
                "worktree " + member["root"]
                in _git(Path(member["source"]), "worktree", "list", "--porcelain", "-z").split("\0")
                for member in layout.members(row)
            )
        ):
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
        or layout.revision(row) != options.revision
    ):
        return {"state": "refused", "reason": "selection_changed"}
    fcntl.flock(3, fcntl.LOCK_EX | fcntl.LOCK_NB)
    if not layout.removable(row):
        return {"state": "retained", "reason": "checkout_retained"}
    with socket.socket(fileno=4) as gate:
        gate.sendall(b"?")
        if gate.recv(1) != b"Y":
            return {"state": "refused", "reason": "writer_unconfirmed"}
    layout.remove(row, 3)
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
    parser.add_argument("--inspect-base-ref")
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
        if options.inspect_base_ref is not None:
            if not options.worktrees or options.after:
                raise ValueError("inspect requires a single project")
            result = dict(
                cwd=str(options.cwd),
                account=account,
                worktrees=[],
                project=layout.project_facts(options.cwd, options.inspect_base_ref),
            )
        elif options.worktrees:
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
    except (OSError, ValueError, LaunchRefused, subprocess.SubprocessError) as error:
        print("checkout request could not be verified", file=sys.stderr)
        raise SystemExit(1) from error
