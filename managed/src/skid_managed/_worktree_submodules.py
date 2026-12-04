"""Determine when git may force-remove the selected worktree's private submodules.

The remote reachability and recursive status checks follow T3's storageCleanup.ts
at bc0f04da94f64b5e487c598761a43b4cf06b2ac9. See LICENSE.t3.
"""

from __future__ import annotations

import os
import subprocess
from pathlib import Path


def removable(root: Path, source: Path, modules: Path, git, checkpoint_refs) -> bool:
    # Git may delete these private databases together with the worktree.
    # Every database below modules must belong to an inspected gitlink.
    inspected = set()
    populated = []
    pending = [(root, source)]
    try:
        while pending:
            checkout, original = pending.pop()
            # Status can omit changes to paths marked assume-unchanged or skip-worktree.
            entries = git(checkout, "ls-files", "-v", "--stage", "-z").split("\0")
            for entry in filter(None, entries):
                if entry[0].islower() or entry[0] == "S":
                    return False
                if not entry.startswith("H 160000 "):
                    continue
                path = entry.split("\t", 1)[1]
                child, durable = checkout / path, original / path
                if child.resolve() != child or not child.is_relative_to(root):
                    return False
                if not (child / ".git").is_file():
                    if os.path.lexists(child) and (not child.is_dir() or any(child.iterdir())):
                        return False
                    continue
                if (child / ".git").is_symlink() or Path(
                    git(child, "rev-parse", "--show-toplevel")
                ) != child:
                    return False
                admin = Path(git(child, "rev-parse", "--absolute-git-dir"))
                if (
                    admin.resolve() != admin
                    or not admin.is_relative_to(modules)
                    or admin in inspected
                    or (admin / "worktrees").exists()
                    or (admin / "objects/info/alternates").exists()
                ):
                    return False
                inspected.add(admin)
                populated.append(child)
                if git(
                    child,
                    "rev-list",
                    "--max-count=1",
                    "HEAD",
                    "--all",
                    "--reflog",
                    "--not",
                    "--remotes",
                ):
                    return False
                if git(child, "fsck", "--connectivity-only", "--unreachable", "--no-progress"):
                    return False
                # Remote reachability protects commits, but a local branch or tag
                # name also belongs to the user. Keep it unless there is a durable
                # copy or it is the ordinary local tracking branch made at clone.
                refs = git(
                    child, "for-each-ref", "--format=%(refname)%00%(objectname)%00%(symref)"
                ).splitlines()
                values = dict(
                    (name, (oid, target)) for name, oid, target in (r.split("\0") for r in refs)
                )
                origin = values.get("refs/remotes/origin/HEAD", ("", ""))[1]
                for ref, (oid, symref) in values.items():
                    if ref.startswith("refs/skid/prompt-checkpoints/"):
                        if symref or (str(admin), ref, oid) not in checkpoint_refs:
                            return False
                        continue
                    if ref.startswith("refs/remotes/"):
                        continue
                    if (
                        ref.startswith("refs/heads/")
                        and origin == "refs/remotes/origin/" + ref.removeprefix("refs/heads/")
                        and oid == values.get(origin, ("", ""))[0]
                    ):
                        continue
                    if (
                        not (durable / ".git").exists()
                        or Path(git(durable, "rev-parse", "--show-toplevel")) != durable
                        or git(durable, "rev-parse", "--verify", ref) != oid
                    ):
                        return False
                pending.append((child, durable))
        if not inspected:
            return False
        paths = [modules]
        while paths:
            path = paths.pop()
            if path.is_symlink() or not path.is_dir():
                return False
            if path in inspected:
                if os.path.lexists(path / "modules"):
                    paths.append(path / "modules")
            else:
                paths.extend(path.iterdir())
        # Rev-list and fsck can take time. Check each populated working tree
        # after the history scan, immediately before authorizing forced removal.
        for checkout in populated:
            if git(
                checkout,
                "status",
                "--porcelain=v1",
                "--ignore-submodules=none",
                "--untracked-files=all",
                "--ignored",
            ):
                return False
        return True
    except (OSError, subprocess.SubprocessError, ValueError):
        return False
