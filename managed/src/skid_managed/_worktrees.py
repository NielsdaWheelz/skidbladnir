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
from typing import Any, NotRequired, TypedDict
from uuid import UUID

from . import _project_layout_commands as commands
from . import _worktree_layout as layout
from ._worker_review import replace_file
from ._worktree_layout import git as _git
from .errors import LaunchRefused


def _record(results: Path, socket_name: str, launch_id: str) -> Path:
    if str(UUID(launch_id)) != launch_id or not re.fullmatch(r"[A-Za-z0-9_-]+", socket_name):
        raise ValueError("invalid worktree launch")
    return results / "checkouts" / f"{launch_id}.json"


def _project_member(source, checkout, planned, branch):
    if not (checkout / ".git").exists():
        return None
    if checkout.resolve() != checkout or checkout == source:
        raise LaunchRefused("project_worktree_layout_invalid_checkout")
    records = _git(source, "worktree", "list", "--porcelain", "-z").split("\0")
    if "worktree " + str(checkout) not in records:
        raise LaunchRefused("project_worktree_layout_invalid_checkout")
    member = dict(planned, source=str(source), root=str(checkout),
                  common=_git(source, "rev-parse", "--path-format=absolute", "--git-common-dir"),
                  base=_git(checkout, "rev-parse", "--verify", "HEAD"))
    member["registration"] = layout.verify_member(member, branch)
    return member


def _drop_unused_branch(member, branch, lease):
    source = Path(member["source"])
    ref = "refs/heads/" + branch
    registrations = _git(source, "worktree", "list", "--porcelain", "-z").split("\0")
    if "branch " + ref not in registrations:
        _git(source, "update-ref", "-d", ref, member["base"], lease=lease)


def _project_rollback_baseline(slots, branch, preferred):
    # A command can also adopt an unselected repository or move an old worktree.
    # Record what existed before the shell had a chance to change it.
    before = {}
    ref = "refs/heads/" + branch
    for source, _, planned in slots:
        try:
            common = planned.get("common") or _git(source, "rev-parse", "--path-format=absolute", "--git-common-dir")
            admin = Path(common, "worktrees")
            existing = set(admin.iterdir()) if admin.exists() else set()
            refs = _git(source, "for-each-ref", "--format=%(refname) %(objectname)", ref)
            old_tip = dict(line.split(" ", 1) for line in refs.splitlines()).get(ref)
            base = old_tip or planned.get("base")
            if not base:
                chosen = layout.repository_base(source, preferred)
                base = _git(source, "rev-parse", "--verify", "--end-of-options", chosen + "^{commit}")
            before[source] = (admin, existing, old_tip, base)
        except (OSError, subprocess.SubprocessError):
            continue  # A successful command can still use other readable repositories.
    return before


def _rollback_project_exit(row, slots, before, created, lease):
    root, branch = Path(row["root"]), row["branch"]
    try:
        if not os.path.samestat(created, root.lstat()):
            return False
    except OSError:
        return False
    empty_parents = set()
    retained = set()
    ref = "refs/heads/" + branch
    for source, checkout, planned in reversed(slots):
        # Keep a parent checkout when a nested member could not be removed.
        if source not in before or any(path.is_relative_to(checkout) for path in retained):
            retained.add(checkout)
            continue
        admin, existing, old_tip, base = before[source]
        try:
            member = _project_member(source, checkout, planned, branch)
            if member is None:
                records = _git(source, "worktree", "list", "--porcelain", "-z").split("\0")
                remaining = _git(source, "for-each-ref", "--format=%(refname)", ref).splitlines()
                if "worktree " + str(checkout) in records or not old_tip and ref in remaining:
                    retained.add(checkout)
                continue
            registration = Path(_git(checkout, "rev-parse", "--absolute-git-dir"))
            if registration.parent != admin or registration in existing or member["base"] != base:
                retained.add(checkout)
                continue
            single = {**row, "root": str(checkout), "repositories": [member]}
            refs = _git(checkout, "for-each-ref", "--contains=HEAD", "--format=%(refname)",
                        "refs/heads/", "refs/remotes/").splitlines()
            if (not old_tip and not set(refs) - {ref}) or not layout.removable(single, allocating=True):
                retained.add(checkout)
                continue
            _git(source, "worktree", "remove", "--", str(checkout), lease=lease)
            if not old_tip:
                _drop_unused_branch(member, branch, lease)
            empty_parents.update(p for p in checkout.parents if p != root and p.is_relative_to(root))
        except (LaunchRefused, OSError, subprocess.SubprocessError):
            retained.add(checkout)
    if not retained:
        empty_parents.add(root)
    for path in sorted(empty_parents, key=lambda p: -len(p.parts)):
        try:
            path.rmdir()
        except OSError:
            pass  # A remaining file, symlink or checkout must stay inspectable.
    return not retained and not os.path.lexists(root)


def _run_project_create(results, record, row, permitted, lease):
    project, root = Path(row["project"]), Path(row["root"])
    receipt = row["layoutCommand"]["create"]
    if receipt["state"] != "ready":
        # A disconnected shell may already have run. Reopening its launch
        # cannot authorize executing the same project side effects twice.
        raise LaunchRefused(receipt.get("reason", "project_worktree_layout_unconfirmed"), retained_root=root)
    text = commands.command(results, project, "create", permitted=permitted)
    if text is None or commands.digest(text) != receipt["sha256"]:
        raise LaunchRefused("project_worktree_layout_requires_approval")
    candidates = {m["source"]: m for m in row["repositories"]}
    sources = {project, *map(Path, row["tracked"]), *map(Path, candidates)}
    anchor = Path(os.path.commonpath(list(sources)))
    slots = [
        (source, root / source.relative_to(anchor), candidates.get(str(source), {}))
        for source in sorted(sources, key=lambda p: (len(p.parts), p))
        if source != project or str(source) in candidates
    ]
    before = _project_rollback_baseline(slots, row["branch"], row["chosenBaseRef"])
    root.mkdir(mode=0o700, parents=True, exist_ok=False)
    created = root.lstat()
    receipt["state"] = "started"
    replace_file(record, json.dumps(row).encode())
    try:
        # Keep the configured branch when it still names the admitted commit.
        # A later branch advance must not silently change what the script creates.
        setup = row
        if (oid := row.get("delegatedBaseOid")) and layout.base_commit(
            project, row["baseRef"], False, inspect=True
        )[0] != oid:
            setup = {**row, "baseRef": oid}
        commands.run(text, setup, "create")
        project_path = Path(row["projectPath"])
        if not project_path.is_dir() or project_path.resolve() != project_path or root.resolve() != root:
            raise LaunchRefused("project_worktree_layout_invalid_checkout")
        adopted = []
        for source, checkout, planned in slots:
            member = _project_member(source, checkout, planned, row["branch"])
            if member is not None:
                adopted.append(member)
        if oid := row.get("delegatedBaseOid"):
            if not any(m["source"] == str(project) and m["base"] == oid for m in adopted):
                raise LaunchRefused("project_worktree_layout_invalid_checkout")
        row.update(repositories=adopted, common=adopted[0]["common"] if adopted else "",
                   base=adopted[0]["base"] if adopted else "", startedFromOrigin=False, laidOutByProject=True)
        row["layoutCommand"]["contentsSha256"] = commands.contents(row)
        receipt["state"] = "succeeded"
    except (LaunchRefused, OSError, subprocess.SubprocessError) as error:
        reason = error.code if isinstance(error, LaunchRefused) else "worktree_setup_required"
        receipt.update(state="failed", reason=reason)
        # Persist the original refusal even if rollback itself is interrupted.
        replace_file(record, json.dumps(row).encode())
        if isinstance(error, commands.CommandExited):
            if _rollback_project_exit(row, slots, before, created, lease):
                row["state"] = "removed"
                replace_file(record, json.dumps(row).encode())
        raise LaunchRefused(reason, retained_root=root if row["state"] != "removed" else None) from error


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
    project_commands,
    require_delegation,
    run_setup_script,
    check_trust,
    trusted_layout,
):
    record = _record(results, socket_name, launch_id)
    record.parent.mkdir(mode=0o700, exist_ok=True)
    source = source_cwd.resolve(strict=True)
    identity = dict(
        launchId=launch_id,
        socket=socket_name,
        source=str(source),
        forkFrom=fork_from,
        provider=provider,
        account=account,
    )
    inherited = None
    try:
        delegated = json.loads((results / f"delegation-{launch_id}.json").read_bytes())
    except FileNotFoundError:
        pass
    else:
        if not isinstance(delegated, dict):
            raise LaunchRefused("delegation_policy_unavailable")
        project_commands = (project_commands and isinstance(delegated.get("modes"), dict)
                            and delegated["modes"].get("permission") == "Full access")
        inherited = delegated.get("worktree")
    if require_delegation and not inherited:
        raise LaunchRefused("delegation_policy_unavailable")
    if inherited:
        if inherited["cwd"] != str(source):
            raise LaunchRefused("worktree_selection_changed")
        base_ref = inherited["baseRef"]
        repositories = inherited.get("repositories")
        start_from_origin = False
    choices = dict(
        selection=None if repositories is None else list(map(str, repositories)),
        requestedBranch=branch,
        baseRef=base_ref,
        startFromOrigin=True if start_from_origin is None else start_from_origin,
        trackedRoots=list(map(str, tracked_roots)),
    )
    if trusted_layout:
        if inherited or not check_trust:
            raise LaunchRefused("worktree_selection_changed")
        choices["trustedLayout"] = {"id": trusted_layout[0], "digest": trusted_layout[1]}
    if inherited and inherited.get("baseOid"):
        choices["delegatedBaseOid"] = inherited["baseOid"]
    with (results / "worktree-operations.lock").open("a+b") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        fresh = not record.exists()
        if not fresh:
            row = json.loads(record.read_bytes())
            layout.members(row)
            if any(row.get(k) != v for k, v in identity.items()) or any(
                row.get(k, [] if k == "trackedRoots" else False if k == "startFromOrigin" else None)
                != v
                for k, v in choices.items()
                if k != "startFromOrigin" or start_from_origin is not None
            ) or row.get("trustedLayout") != choices.get("trustedLayout"):
                raise LaunchRefused("worktree_selection_changed")
            if row["state"] == "removed":
                failure = row.get("layoutCommand", {}).get("create", {}).get("reason")
                raise LaunchRefused(failure or "worktree_removed")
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
                project_commands,
                delegation=inherited,
                check_trust=check_trust,
                trusted_layout=trusted_layout,
            )
            row = {**identity, **choices, **plan, "state": "allocating"}
        cwd = Path(row["cwd"])
        if row["state"] != "allocating":
            layout.revision(row)
            if not cwd.is_dir():
                raise LaunchRefused("worktree_unavailable")
            return cwd
        if check_trust and not fresh:
            from ._claude_trust import require_worktree_trust

            members = row["repositories"]
            require_worktree_trust(
                source, cwd, (Path(member["source"]) for member in members),
                plain=not any(cwd.is_relative_to(Path(member["root"])) for member in members),
                exact=trusted_layout is not None,
            )
        if fresh:
            replace_file(record, json.dumps(row).encode())
        active_branch = row["branch"]
        try:
            if "layoutCommand" in row:
                _run_project_create(results, record, row, project_commands, lock.fileno())
            else:
                if not (Path(row["project"]) / ".git").exists():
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
            if not project_commands or not run_setup_script:
                row["skipProjectSetup"] = True
            replace_file(record, json.dumps(row).encode())
            return cwd
        except (LaunchRefused, OSError, subprocess.CalledProcessError):
            # Only the generated checkouts in our recorded plan can be rolled back.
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
    project_commands=True,
    require_delegation=False,
    run_setup_script=True,
    check_trust=False,
    trusted_layout: tuple[str, str] | None = None,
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
            project_commands,
            require_delegation,
            run_setup_script,
            check_trust,
            trusted_layout,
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
            workspace_trusted(path, exact=path == cwd and bool(row.get("trustedLayout")))
            for path in {cwd, *(Path(m["root"]) for m in layout.members(row))}
        ):
            raise LaunchRefused("workspace_trust_required")
    return [
        p
        for m in layout.members(row)
        if not (p := Path(m["root"])).is_relative_to(cwd) and not cwd.is_relative_to(p)
    ]


def attached_record(results, app_thread, cwd):
    for path in (results / "checkouts").glob("*.json"):
        row = json.loads(path.read_bytes())
        if row.get("thread") == app_thread and row["state"] == "bound" and row["cwd"] == str(cwd):
            layout.members(row)
            return path
    return None


def _attached_row(results, app_thread, cwd):
    if path := attached_record(results, app_thread, cwd):
        row = json.loads(path.read_bytes())
        layout.revision(row)
        return row
    return None


class DelegatedWorktree(TypedDict):
    cwd: str
    baseRef: str
    baseOid: NotRequired[str]
    repositories: NotRequired[list[str]]


def delegated_worktree(results: Path, app: str, cwd: Path) -> DelegatedWorktree:
    """Capture the parent's local commit before its immutable child task is accepted."""
    cwd = cwd.resolve(strict=True)
    row = _attached_row(results, app, cwd)
    source = Path(row["source"]) if row else cwd
    project, is_git, tracked = layout.project_for_layout(source)
    plan: DelegatedWorktree = {"cwd": str(source), "baseRef": "HEAD"}
    if is_git:
        head = layout.optional_git(cwd, "rev-parse", "--verify", "HEAD^{commit}")
        if not head or not layout.optional_git(project, "rev-parse", "--verify", head + "^{commit}"):
            raise LaunchRefused("parent_checkout_commit_unavailable")
        branch = layout.optional_git(cwd, "symbolic-ref", "--short", "HEAD")
        plan["baseRef"] = plan["baseOid"] = head
        if branch and layout.optional_git(project, "rev-parse", "--verify", "refs/heads/" + branch) == head:
            plan["baseRef"] = branch
    else:
        # An existing plain task folder can delegate only the repositories it checked out.
        selected = [Path(m["source"]) for m in layout.members(row)] if row else layout.default_repositories(tracked)
        configured = commands.configured(project).get("create")
        if not configured and not any(layout.project_head(repo) for repo in selected):
            raise LaunchRefused("delegated_worktree_needs_repository")
        if row:
            plan.update(baseRef=row["branch"], repositories=list(map(str, selected)))
    return plan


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
            else row["branch"]
        )
        return dict(
            launchId=row["launchId"],
            projectWorkspaceRoot=row["project"],
            branch=branch,
            worktreePath=row["cwd"],
        )
    return None


def _clean_for_removal(record, row, *, allocating=False, checkpoint_refs=frozenset()):
    """Execute a confirmed project's teardown at most once, then verify ordinary git cleanup."""
    custom = row.get("layoutCommand")
    if not custom:
        return layout.removable(row, checkpoint_refs=checkpoint_refs, allocating=allocating)
    if custom["create"]["state"] != "succeeded":
        return False
    prior = custom.get("remove")
    if prior:
        return (prior["state"] == "succeeded" and not Path(row["root"]).is_symlink()
                and layout.removable(row, checkpoint_refs=checkpoint_refs, missing_ok=True))
    if not layout.removable(row, checkpoint_refs=checkpoint_refs, allocating=allocating, project_teardown=True):
        return False
    try:
        teardown = commands.command(record.parent.parent, Path(row["project"]), "remove")
    except LaunchRefused:
        teardown = None
    if teardown is None:
        return layout.removable(row, checkpoint_refs=checkpoint_refs, allocating=allocating)
    custom["remove"] = {"state": "started", "sha256": commands.digest(teardown)}
    replace_file(record, json.dumps(row).encode())
    try:
        commands.run(teardown, row, "remove")
    except (LaunchRefused, OSError):
        custom["remove"]["state"] = "failed"
        replace_file(record, json.dumps(row).encode())
        return False
    custom["remove"]["state"] = "succeeded"
    replace_file(record, json.dumps(row).encode())
    return not Path(row["root"]).is_symlink() and layout.removable(row, checkpoint_refs=checkpoint_refs, missing_ok=True)


def discard_locked(record, row, lease):
    try:
        members = layout.members(row)
        if row["state"] not in ("allocating", "allocated"):
            return row["state"] == "removed"
        if not _clean_for_removal(record, row, allocating=True):
            return False
        layout.remove(row, lease)
        # A failed preflight never handed these newly created branches to a
        # conversation. Remove only a still-unclaimed ref at its original tip.
        for m in members:
            if m.get("registration"):
                _drop_unused_branch(m, row["branch"], lease)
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
        try:
            members = layout.members(record)
        except LaunchRefused:
            continue
        if str(source) in (record["source"], record["project"], record["cwd"]) or (
            common and any(m["common"] == common for m in members)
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
                    "project": Path(r["project"]).name,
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
    from . import _prompt_checkpoint

    checkpoint_refs = _prompt_checkpoint.checkout_refs(results, row)
    if not layout.removable(row, project_teardown=bool(row.get("layoutCommand")), checkpoint_refs=checkpoint_refs):
        return {"state": "retained", "reason": "checkout_retained"}
    with socket.socket(fileno=4) as gate:
        gate.sendall(b"?")
        if gate.recv(1) != b"Y":
            return {"state": "refused", "reason": "writer_unconfirmed"}
    # The host's writer check can block. Recheck after it, before running any
    # project command, so an edit made during confirmation is preserved.
    if layout.revision(row) != options.revision:
        return {"state": "refused", "reason": "selection_changed"}
    if not _clean_for_removal(path, row, checkpoint_refs=checkpoint_refs):
        return {"state": "retained", "reason": "checkout_retained"}
    layout.remove(row, 3, checkpoint_refs=checkpoint_refs)
    row["state"] = "removed"
    replace_file(path, json.dumps(row).encode())
    try:
        _prompt_checkpoint.discard_checkout(checkpoint_refs)
    except (OSError, subprocess.SubprocessError):
        return {"state": "applied", "reason": "checkpoint_refs_retained"}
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
    except (OSError, ValueError, LaunchRefused, subprocess.SubprocessError) as error:
        print("checkout request could not be verified", file=sys.stderr)
        raise SystemExit(1) from error
