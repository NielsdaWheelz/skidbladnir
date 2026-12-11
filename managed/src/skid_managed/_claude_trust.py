"""Inspect Claude's own trust decision without loading settings from the project."""

from __future__ import annotations

import argparse
import asyncio
import fcntl
import json
import os
import subprocess
import unicodedata
from collections.abc import Iterable
from pathlib import Path


def _locations(cwd: Path, home: Path) -> tuple[Path, tuple[Path, ...]]:
    parents = (cwd, *cwd.parents)
    checkout = next((p for p in parents if os.path.lexists(p / ".git")), None)
    if checkout is None:
        return cwd, tuple(p for p in parents if p != home)
    if (checkout / ".git").is_symlink():
        raise ValueError("cannot establish the native git root")
    # A linked worktree shares the registered main checkout. A nested
    # repository can never inherit trust from the enclosing repository.
    output = subprocess.check_output(
        ["/usr/bin/git", "-C", str(checkout), "worktree", "list", "--porcelain", "-z"],
        stdin=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        env={"PATH": os.defpath, "HOME": str(home), "GIT_OPTIONAL_LOCKS": "0"},
        timeout=2,
    )
    records = [row.split(b"\0") for row in output.split(b"\0\0") if row]
    if not records or b"bare" in records[0] or not records[0][0].startswith(b"worktree "):
        raise ValueError("cannot establish the native main checkout")
    main = Path(os.fsdecode(records[0][0][9:])).resolve(strict=True)
    if not main.is_dir() or not any(
        fields[0].startswith(b"worktree ")
        and Path(os.fsdecode(fields[0][9:])).resolve() == checkout
        and b"bare" not in fields
        for fields in records
    ):
        raise ValueError("unregistered native checkout")
    candidates = tuple(p for p in parents if p == checkout or checkout in p.parents)
    return main, (main, *candidates)


def _config(path: Path) -> dict:
    try:
        value = json.loads(path.read_bytes())
    except FileNotFoundError:
        return {}
    if not isinstance(value, dict) or not isinstance(value.get("projects", {}), dict):
        raise ValueError("invalid native account settings")
    return value


def inspect(directory: Path, *, session_home: bool = False, planned: bool = False) -> dict[str, str]:
    cwd = directory.resolve(strict=not planned)
    home = Path.home().resolve(strict=True)
    if not directory.is_absolute() or not cwd.is_dir() and (
        not planned or directory != cwd or os.path.lexists(cwd)
        or any(p.exists() and not p.is_dir() for p in cwd.parents)
    ):
        raise ValueError("workspace must be an existing absolute directory")
    if cwd == home:
        return {
            "cwd": str(cwd),
            "root": str(cwd),
            "scope": "session",
            "state": "trusted" if session_home else "needs_approval",
        }
    root, candidates = _locations(cwd, home)
    return _project_decision(cwd, home, root, candidates, _projects(home))


def _projects(home):
    account = Path(os.environ.get("CLAUDE_CONFIG_DIR") or home)
    if not account.is_absolute():
        raise ValueError("invalid native account")
    return _config(account / ".claude.json").get("projects", {})


def _project_decision(cwd, home, root, candidates, projects):
    if root == home:
        # A git worktree with the home directory as its registered main root
        # cannot turn a home decision into durable account-wide authority.
        raise ValueError("unsupported native home checkout scope")
    for candidate in candidates:
        if candidate == home:
            continue
        grant = projects.get(unicodedata.normalize("NFC", str(candidate)))
        if isinstance(grant, dict) and grant.get("hasTrustDialogAccepted") is True:
            return {
                "cwd": str(cwd),
                "root": str(root),
                "scope": "project",
                "state": "trusted",
                "trustedBy": str(candidate),
            }
    return {"cwd": str(cwd), "root": str(root), "scope": "project", "state": "needs_approval"}


def worktree_root_views(sources: Iterable[Path]) -> list[dict[str, str]]:
    home = Path.home().resolve(strict=True)
    projects = _projects(home)
    roots = {}
    for source in sources:
        if not os.path.lexists(source / ".git"):
            raise ValueError("missing native checkout")
        root, _ = _locations(source, home)
        if root not in roots:
            roots[root] = _project_decision(root, home, root, (root,), projects)
    return list(roots.values())


def require_worktree_sources(source: Path, repositories: Iterable[Path], *, plain: bool) -> None:
    from .errors import LaunchRefused

    if (plain and inspect(source)["state"] != "trusted"
        or any(view["state"] != "trusted" for view in worktree_root_views(repositories))):
        raise LaunchRefused("workspace_trust_required")


def require_worktree_trust(
    source: Path, cwd: Path, repositories: Iterable[Path], *, plain: bool, exact: bool = False
) -> None:
    from .errors import LaunchRefused

    require_worktree_sources(source, repositories, plain=plain)
    if plain:
        view = inspect(cwd, planned=True)
        if view["state"] != "trusted" or exact and (
            view["root"] != str(cwd) or view.get("trustedBy") != str(cwd)
        ):
            raise LaunchRefused("workspace_trust_required")


def planned_worktree_trusted(source: Path, target: Path) -> bool:
    """A linked checkout can use only the main checkout grant or its own exact grant."""
    try:
        home = Path.home().resolve(strict=True)
        root, _ = _locations(source, home)
        return _project_decision(target, home, root, (root, target), _projects(home))["state"] == "trusted"
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError):
        return False


def workspace_trusted(directory: Path, *, session_home: bool = False, exact: bool = False) -> bool:
    try:
        view = inspect(directory, session_home=session_home)
        return view["state"] == "trusted" and (not exact or view["root"] == view.get("trustedBy") == str(directory))
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError):
        return False


def _covers_root(view: dict[str, str]) -> bool:
    # A repository grant is checked first. A remaining subfolder grant
    # admits the selected cwd without granting its whole repository.
    return view["state"] == "trusted" and (
        view["cwd"] == view["root"] or view.get("trustedBy") == view["root"]
    )


async def _native_grant(executable: Path, cwd: Path, root: Path) -> bool | None:
    from claude_agent_sdk import ClaudeAgentOptions

    from .claude_sdk import session_client

    options = ClaudeAgentOptions(
        cli_path=executable,
        cwd=cwd,
        tools=[],
        setting_sources=[],
        strict_mcp_config=True,
        mcp_servers={},
        settings='{"disableAllHooks":true}',
        extra_args={"bare": None, "no-session-persistence": None},
    )
    client = session_client(options, root)
    try:
        await client.connect()
        reply = await client.get_server_info() or {}
        return reply.get("workspace_trust_recorded")
    finally:
        await client.disconnect()


def _grant(view, executable: Path, cwd: Path, root: Path, *, exact: bool = False):
    def covered(row):
        return _covers_root(row) and (not exact or row.get("trustedBy") == str(root))

    if view["scope"] != "project" or str(root) != view["root"]:
        view.update(root=str(root), scope="project", state="refused", reason="workspace_selection_changed")
    elif covered(view):
        view["state"] = "observed"
    else:
        recorded = asyncio.run(_native_grant(executable, cwd, root))
        confirmed = inspect(cwd)
        if recorded is True and confirmed["root"] == view["root"] and covered(confirmed):
            view.update(state="applied", trustedBy=confirmed["trustedBy"])
        elif recorded is False and confirmed["root"] == view["root"] and not covered(confirmed):
            view.update(state="refused", reason="native_workspace_trust_not_recorded")
        else:
            view["state"] = "unknown"
    return view


def _worktree_preview(options, selection):
    from ._worktree_layout import worktree_shape

    shape = worktree_shape(options.worktree_results, options.cwd, selection, options.worktree_id)
    roots = worktree_root_views(shape.sources)
    if shape.git:
        return roots
    source = inspect(shape.source)
    if source["scope"] != "project":
        raise ValueError("unsupported workspace source")
    if source["state"] != "trusted":
        if source["root"] != str(shape.source):
            raise ValueError("the plain source is not an exact native trust root")
        if not any(row["root"] == source["root"] for row in roots):
            roots.insert(0, source)
    # An inherited native grant already authorizes the original generation-based layout.
    if inspect(shape.root.parent, planned=True)["state"] != "trusted":
        future = inspect(shape.cwd, planned=True)
        if future["root"] != str(shape.cwd):
            raise ValueError("the generated cwd is not a native trust root")
        future.update(state="needs_approval", worktree={"root": str(shape.root), "digest": shape.proof()})
        future.pop("trustedBy", None)
        roots.append(future)
    return roots


def _grant_worktree(options, selection):
    from ._worktree_layout import stamp, worktree_shape
    from .errors import LaunchRefused

    results = options.worktree_results
    results.mkdir(mode=0o700, parents=True, exist_ok=True)
    with (results / "worktree-operations.lock").open("a+b") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise LaunchRefused("worktree_busy") from None
        shape = worktree_shape(results, options.cwd, selection, options.worktree_id)
        cwd, root = shape.cwd, shape.root
        if (shape.git or cwd != options.grant or root != options.worktree_root
            or shape.proof() != options.worktree_proof
            or os.path.lexists(root) or inspect(cwd, planned=True)["root"] != str(cwd)):
            raise LaunchRefused("workspace_selection_changed")
        require_worktree_sources(shape.source, shape.sources, plain=True)
        # The signed trust operation owns only this empty cwd, never a checkout.
        # A missing process result or nonempty path is not permission to adopt it.
        created = []
        try:
            paths = [root, *reversed([p for p in (cwd, *cwd.parents) if p != root and p.is_relative_to(root)])]
            for path in paths:
                path.mkdir(mode=0o700, parents=path == root, exist_ok=False)
                created.append((path, stamp(path, path)))
            try:
                effect = _grant(inspect(cwd), options.executable, cwd, cwd, exact=True)
            except ValueError as error:
                raise RuntimeError("the native trust decision is unconfirmed") from error
        finally:
            for path, identity in reversed(created):
                if stamp(path, path) != identity:
                    raise RuntimeError("the grant directory changed")
                path.rmdir()
        return effect


def main(arguments: list[str]) -> None:
    from ._retained_conversations import scope
    from .errors import AgentRuntimeError, LaunchRefused

    parser = argparse.ArgumentParser(description="inspect or grant one native Claude workspace")
    parser.add_argument("provider", choices=["claude"])
    parser.add_argument("--account-home", required=True, type=Path)
    parser.add_argument("--expected-account", required=True)
    parser.add_argument("--executable", required=True, type=Path)
    parser.add_argument("--cwd", required=True, type=Path)
    parser.add_argument("--grant", type=Path)
    parser.add_argument("--planned-scratch", action="store_true")
    parser.add_argument("--worktree-results", type=Path)
    parser.add_argument("--worktree-id")
    parser.add_argument("--worktree-proof")
    parser.add_argument("--worktree-root", type=Path)
    parser.add_argument("--observe-worktree-root", type=Path)
    repositories = parser.add_mutually_exclusive_group()
    repositories.add_argument("--repo", action="append", type=Path)
    repositories.add_argument("--no-repos", action="store_true")
    options = parser.parse_args(arguments)
    account = options.account_home
    try:
        if not account.is_absolute() or scope("Claude", account) != options.expected_account:
            raise ValueError("the native account changed")
        if account.resolve() == (Path.home() / ".claude").resolve():
            os.environ.pop("CLAUDE_CONFIG_DIR", None)
        else:
            os.environ["CLAUDE_CONFIG_DIR"] = str(account)
        if options.worktree_results is not None:
            from uuid import UUID

            if (str(UUID(options.worktree_id or "")) != options.worktree_id or options.planned_scratch
                or options.observe_worktree_root or bool(options.worktree_proof) != bool(options.grant)
                or bool(options.worktree_root) != bool(options.grant)):
                raise ValueError("conflicting workspace operations")
            cwd = options.cwd.resolve(strict=True)
            if cwd != options.cwd or not cwd.is_dir():
                raise ValueError("invalid checkout source")
            selection = [] if options.no_repos else options.repo
            if options.grant is None:
                print(json.dumps(_worktree_preview(options, selection)))
                return
            # An exception from the executable or cleanup is not a definite
            # refusal. The saved decision may only observe from here.
            try:
                effect = _grant_worktree(options, selection)
            except (RuntimeError, OSError, subprocess.SubprocessError):
                effect = {"cwd": str(options.grant), "root": str(options.grant), "scope": "project", "state": "unknown"}
            print(json.dumps(effect))
            return
        if options.observe_worktree_root:
            root = options.observe_worktree_root
            cwd = options.cwd
            if options.grant or not cwd.is_relative_to(root) or os.path.lexists(root):
                raise ValueError("the generated workspace is not clear")
            view = inspect(cwd, planned=True)
            if view["root"] != str(cwd):
                raise ValueError("the generated workspace root changed")
            print(json.dumps(view))
            return
        if options.planned_scratch and options.grant is not None:
            raise ValueError("workspace must exist before granting it")
        view = inspect(options.cwd, planned=options.planned_scratch)
    except (OSError, ValueError, RuntimeError, AgentRuntimeError, LaunchRefused, subprocess.SubprocessError) as error:
        if options.grant is None:
            raise SystemExit(1) from None
        # No native writer has been opened. Return the requested selection so
        # the host can settle this exact decision even if its directory moved.
        reason = "workspace_inspection_failed"
        if isinstance(error, LaunchRefused) and error.code in (
            "worktree_busy", "workspace_selection_changed", "workspace_trust_required"
        ):
            reason = error.code
        print(
            json.dumps(
                {
                    "cwd": str(options.grant if options.worktree_results else options.cwd),
                    "root": str(options.grant),
                    "scope": "project",
                    "state": "refused",
                    "reason": reason,
                }
            )
        )
        return
    if options.grant is not None:
        view = _grant(view, options.executable, options.cwd, options.grant)
    print(json.dumps(view))
