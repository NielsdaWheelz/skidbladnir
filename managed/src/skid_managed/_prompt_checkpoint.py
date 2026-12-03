"""A prompt's file baseline belongs to the registered worktrees of its app thread."""

from __future__ import annotations

import json
import shutil
import sqlite3
import subprocess
import time
from collections.abc import Iterable
from contextlib import ExitStack
from pathlib import Path
from tempfile import TemporaryDirectory
from typing import Any

from . import _worktree_layout as layout
from .errors import LaunchRefused

_ERRORS = (OSError, ValueError, KeyError, TypeError, subprocess.SubprocessError, LaunchRefused)


def checkout(results: Path, app: str, cwd: str | None, account: str) -> dict[str, Any] | None:
    if not cwd:
        return None
    for path in (results / "checkouts").glob("*.json"):
        row = json.loads(path.read_bytes())
        if (row.get("thread"), row.get("state"), row.get("cwd"), row.get("account")) == (
            app,
            "bound",
            cwd,
            account,
        ):
            layout.revision(row)
            return row
    return None


def exclusive(results: Path, app: str, root: Path) -> bool:
    # Archived and disconnected app threads still own their saved folders.
    for path in results.glob("managed-*.identity.json"):
        row = json.loads(path.read_bytes())
        if row["thread"] != app and Path(row["cwd"]).resolve().is_relative_to(root):
            return False
    return True


def available(
    results: Path, app: str, account: str, cwd: str | None, snapshot: dict[str, Any]
) -> bool:
    row = json.loads((results / "checkouts" / (snapshot["launch"] + ".json")).read_bytes())
    try:
        layout.members(row)
    except LaunchRefused:
        return False
    return (
        (
            row.get("thread"),
            row.get("state"),
            row.get("account"),
            row.get("cwd"),
            row.get("registration"),
        )
        == (app, "bound", account, cwd, snapshot["registration"])
        and row["root"] == snapshot["root"]
        and exclusive(results, app, Path(row["root"]))
    )


def _scope(member: Path, roots: Iterable[Path]) -> list[str]:
    return [
        ".",
        *(
            f":(exclude,top,literal){path.relative_to(member)}"
            for path in roots
            if path != member and path.is_relative_to(member)
        ),
    ]


def _members(row: dict[str, Any]) -> list[layout.CheckoutMember]:
    members = list(layout.members(row))
    roots = {Path(m["root"]) for m in members}
    for parent in tuple(members):
        root = Path(parent["root"])
        if not (root / ".gitmodules").is_file():
            continue
        private = Path(layout.git(root, "rev-parse", "--absolute-git-dir")) / "modules"
        paths = layout.git(
            root,
            "submodule",
            "foreach",
            "--quiet",
            "--recursive",
            'printf "%s\\0" "$displaypath"',
            timeout=3,
        )
        for rel in sorted(filter(None, paths.split("\0"))):
            child = root / rel
            if child in roots:
                continue
            common = Path(
                layout.git(child, "rev-parse", "--path-format=absolute", "--git-common-dir")
            )
            if (
                not child.is_relative_to(root)
                or child.resolve(strict=True) != child
                or not common.resolve(strict=True).is_relative_to(private)
            ):
                raise ValueError("the submodule no longer belongs to this checkout")
            member = layout.CheckoutMember(
                source=str(child),
                root=str(child),
                common=str(common),
                base=layout.git(child, "rev-parse", "HEAD"),
            )
            member["registration"] = layout.verify_member(member)
            roots.add(child)
            members.append(member)
    return members


def _capture_tree(results: Path, root: Path, scope: list[str], ref: str, deadline: float) -> str:
    with TemporaryDirectory(prefix="prompt-index-", dir=results) as temporary:
        index = Path(temporary) / "index"

        def git(*args: str, private: bool = False, stdin: str | None = None) -> str:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise TimeoutError
            return layout.git(
                root,
                "-c",
                "core.fsmonitor=false",
                "-c",
                "core.splitIndex=false",
                "-c",
                "splitIndex.sharedIndexExpire=never",
                *args,
                index_file=index if private else None,
                timeout=remaining,
                stdin_text=stdin,
            )

        # A saved baseline is immutable across an interrupted queued admission.
        found = git("for-each-ref", "--format=%(objectname)", ref)
        if found:
            return found
        real_index = Path(git("rev-parse", "--path-format=absolute", "--git-path", "index"))
        shutil.copy2(real_index, index)
        sparse = (
            git("config", "--type=bool", "--default=false", "--get", "core.sparseCheckout")
            == "true"
        )
        # Keep the user's staged filenames and stat cache. A flag may hide an actual working edit.
        rows = git("ls-files", "-v", "-z", "--", *scope, private=True).split("\0")
        assumed = [row[2:] for row in rows if row and row[0].islower()]
        skipped = [row[2:] for row in rows if row[:1].upper() == "S"]
        if sparse and skipped:
            included = git("sparse-checkout", "check-rules", "-z", stdin="\0".join(skipped) + "\0")
            skipped = [name for name in included.split("\0") if name]
        for flag, names in (("--no-assume-unchanged", assumed), ("--no-skip-worktree", skipped)):
            if names:
                git(
                    "update-index",
                    flag,
                    "-z",
                    "--stdin",
                    private=True,
                    stdin="\0".join(names) + "\0",
                )
        git("add", *(["--sparse"] if sparse else []), "-A", "--", *scope, private=True)
        tree = git("write-tree", private=True)
        git("update-ref", ref, tree, "")
        return tree


def capture(
    results: Path, app: str, cwd: str | None, account: str, action: str
) -> dict[str, Any] | None:
    try:
        row = checkout(results, app, cwd, account)
        if row is None or not exclusive(results, app, Path(row["root"])):
            return None
        members = _members(row)
        if any(not member.get("registration") for member in members):
            return None
    except _ERRORS:
        return None
    files = []
    deadline = time.monotonic() + 5
    for i, member in enumerate(members):
        root = Path(member["root"])
        ref = f"refs/skid/prompt-checkpoints/{app}/{row['launchId']}/{action}/{i}"
        try:
            tree = _capture_tree(
                results, root, _scope(root, (Path(m["root"]) for m in members)), ref, deadline
            )
        except _ERRORS:
            tree = ""
        files.append(
            dict(
                root=str(root),
                registration=member.get("registration"),
                common=member["common"],
                label=Path(member["source"]).name,
                ref=ref,
                tree=tree,
            )
        )
    return dict(
        root=row["root"], registration=row["registration"], launch=row["launchId"], members=files
    )


def _writable_member(m: dict[str, Any]) -> None:
    root = Path(m["root"])
    if (
        root.resolve(strict=True) != root
        or Path(layout.git(root, "rev-parse", "--show-toplevel")).resolve() != root
    ):
        raise ValueError("the selected checkout moved")
    directory = Path(layout.git(root, "rev-parse", "--absolute-git-dir"))
    pending = (
        "index.lock",
        "MERGE_HEAD",
        "CHERRY_PICK_HEAD",
        "REVERT_HEAD",
        "rebase-merge",
        "rebase-apply",
        "sequencer",
        "BISECT_START",
    )
    if any((directory / f).exists() for f in pending) or layout.git(
        root, "ls-files", "--unmerged", "-z"
    ):
        raise ValueError(f"git is busy in {root}")


def prepare(results: Path, app: str, cwd: str | None, account: str, saved: dict[str, Any]) -> None:
    row = checkout(results, app, cwd, account)
    if (
        row is None
        or row["root"] != saved["root"]
        or row["registration"] != saved["registration"]
        or not exclusive(results, app, Path(row["root"]))
    ):
        raise ValueError("the worktree is shared or its owner changed")
    members = _members(row)
    if [(m["root"], m["common"], m.get("registration")) for m in members] != [
        (m["root"], m["common"], m["registration"]) for m in saved["members"]
    ]:
        raise ValueError("the selected worktrees changed")
    if not any(m["tree"] for m in saved["members"]):
        raise ValueError("this prompt has no saved file checkpoint")
    for m in saved["members"]:
        if not m["tree"]:
            continue
        root = Path(m["root"])
        _writable_member(m)
        if layout.git(root, "rev-parse", "--verify", m["ref"] + "^{tree}") != m["tree"]:
            raise ValueError("the selected file checkpoint changed")


def restore(saved: dict[str, Any]) -> tuple[list[str], list[str]]:
    """Distinguish untouched repositories from an attempted restore with no readback."""
    unchanged, uncertain = [], []
    deadline = time.monotonic() + 20
    members = saved["members"]
    for m in members:
        root = Path(m["root"])
        scope = _scope(root, (Path(m["root"]) for m in members))
        if not m["tree"]:
            unchanged.append(str(root))
            continue
        started = False

        def git(*arguments: str, cwd: Path = root) -> str:
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise TimeoutError
            return layout.git(cwd, *arguments, timeout=remaining)

        try:
            _writable_member(m)
            if git("ls-files", "--cached", "--with-tree=" + m["tree"], "-z", "--", *scope):
                sparse = git(
                    "config", "--type=bool", "--default=false", "--get", "core.sparseCheckout"
                )
                started = True
                git(
                    "restore",
                    "--source",
                    m["tree"],
                    "--worktree",
                    "--staged",
                    *([] if sparse == "true" else ["--ignore-skip-worktree-bits"]),
                    "--",
                    *scope,
                )
            try:
                started = True
                for _ in range(4):
                    if not git("clean", "-fd", "--", *scope):
                        break
                if git("clean", "-dn", "--", *scope) or git(
                    "diff", m["tree"], "--name-only", "-z", "--", *scope
                ):
                    raise ValueError("the worktree still differs from its checkpoint")
            finally:
                layout.git(root, "reset", "-q", "HEAD", "--", *scope, timeout=3)
        except _ERRORS:
            (uncertain if started else unchanged).append(str(root))
    return unchanged, uncertain


def discard_refs(snapshot: dict[str, Any]) -> None:
    for member in snapshot["members"]:
        directory = Path(member["common"])
        if member["tree"] and directory.is_dir():
            git = ("--git-dir", str(directory))
            if layout.git(
                directory, *git, "for-each-ref", "--format=%(objectname)", member["ref"], timeout=3
            ):
                layout.git(
                    directory, *git, "update-ref", "-d", member["ref"], member["tree"], timeout=3
                )


def checkout_refs(results: Path, row: dict[str, Any]) -> frozenset[tuple[str, str, str]]:
    """Bind the saved prompt's tree to the still registered checkout before removal."""
    from ._app_history import AppHistory

    try:
        app, launch = row["thread"], row["launchId"]
        snapshots = AppHistory.checkout_checkpoints(results, app, launch, row["account"])
        if not snapshots:
            return frozenset()
        members = {(m["root"], m.get("registration"), m["common"]) for m in _members(row)}
        found = set()
        for action, saved in snapshots:
            if saved["root"] != row["root"] or saved["registration"] != row["registration"]:
                continue
            for i, m in enumerate(saved["members"]):
                ref = f"refs/skid/prompt-checkpoints/{app}/{launch}/{action}/{i}"
                if (m["ref"] == ref and m["tree"] and
                        (m["root"], m["registration"], m["common"]) in members):
                    found.add((m["common"], ref, m["tree"]))
        return frozenset(found)
    except (*_ERRORS, sqlite3.Error):
        return frozenset()


def discard_checkout(refs: frozenset[tuple[str, str, str]]) -> None:
    """Only delete a recorded, unchanged direct ref which survived checkout removal."""
    for common, ref, oid in refs:
        directory = Path(common)
        if directory.is_dir():
            git = ("--git-dir", common)
            current = layout.git(directory, *git, "for-each-ref",
                                 "--format=%(refname)%00%(objectname)%00%(symref)", ref)
            if current == f"{ref}\0{oid}\0":
                layout.git(directory, *git, "update-ref", "--no-deref", "-d", ref, oid)


def entering(results: Path, cwd: str) -> ExitStack:
    """Occupy all enclosing registered folders until the new writer's identity is visible."""
    import fcntl

    path = Path(cwd).resolve()
    with ExitStack() as locks:
        for record in (results / "checkouts").glob("*.json"):
            try:
                row = json.loads(record.read_bytes())
                matches = row.get("state") == "bound" and path.is_relative_to(Path(row["root"]))
            except (OSError, ValueError, TypeError, KeyError):
                # A damaged registry cannot authorize a restore. It need not prevent an ordinary launch.
                continue
            if matches:
                lock = locks.enter_context(record.with_suffix(".prompt-restore.lock").open("a+b"))
                try:
                    fcntl.flock(lock, fcntl.LOCK_SH | fcntl.LOCK_NB)
                except OSError:
                    raise LaunchRefused("worktree_file_restore_in_progress") from None
        return locks.pop_all()


def reserve(
    results: Path,
    app: str,
    cwd: str | None,
    account: str,
    saved: dict[str, Any],
    witnessed_root: str,
):
    import fcntl

    row = checkout(results, app, cwd, account)
    if not row or row["root"] != witnessed_root or saved["root"] != witnessed_root:
        raise ValueError("the selected worktree no longer belongs to this conversation")
    lock = (results / "checkouts" / (row["launchId"] + ".prompt-restore.lock")).open("a+b")
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        prepare(results, app, cwd, account, saved)
    except BaseException:
        lock.close()
        raise
    return lock
