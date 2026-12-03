"""Attach one tracked source to its existing app checkout under the allocation lease."""

import fcntl
import json
import os
import subprocess
from pathlib import Path

from . import _worktree_layout as layout
from ._claude_trust import planned_worktree_trusted, workspace_trusted
from ._worker_review import replace_file
from .errors import LaunchRefused


def with_geometry(row):
    # Single-repository records predate the explicit project/task-folder map.
    # The source repository and the registered worktree determine that map.
    if "repositories" in row:
        return row
    root = Path(row["root"])
    project = Path(layout.git(Path(row["source"]), "rev-parse", "--show-toplevel"))
    member, = layout.members(row)
    layout.verify_member(member)
    if layout.git(project, "rev-parse", "--path-format=absolute", "--git-common-dir") != member["common"]:
        raise LaunchRefused("worktree_selection_changed")
    return {**row, "project": str(project), "projectPath": str(root),
            "repositories": [{**member, "source": str(project)}]}


def candidates(row):
    project = Path(row["project"])
    extra = [Path(s) for s in row.get("trackedRoots", ())]
    # Old registrations also kept the explicit external roots in the tracked set.
    extra.extend(Path(s) for s in row.get("tracked", ()) if not Path(s).is_relative_to(project))
    return set(layout.discover(project)) | set(extra)


def eligible(row):
    used = {m["source"] for m in layout.members(row)}
    choices = []
    pending = row.get("addingRepository")
    for path in sorted(candidates(row)):
        if pending and pending["source"] != str(path):
            continue
        if str(path) in used or not (path / ".git").exists():
            continue
        try:
            mapped_root(row, path)
            if not layout.project_head(path) or layout.git(path, "rev-parse", "--show-superproject-working-tree"):
                continue
        except (OSError, ValueError, LaunchRefused, subprocess.CalledProcessError):
            continue
        choices.append(str(path))
    return choices


def offer(record):
    if not record:
        return None
    try:
        choices = eligible(with_geometry(json.loads(record.read_bytes())))
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError, LaunchRefused):
        return None
    if choices:
        return {"operation": "worktree.repository.add", "label": "Add a repository to this worktree",
                "forms": [{"fields": [{"key": "repository", "label": "Tracked repository",
                                       "kind": "choice", "required": True, "choices": choices}]}]}
    return None


def mapped_root(row, source):
    project, project_path, root = map(Path, (row["project"], row["projectPath"], row["root"]))
    relative = project_path.relative_to(root)
    anchor = project
    for _ in relative.parts:
        anchor = anchor.parent
    if project.relative_to(anchor) != relative or not source.is_relative_to(anchor):
        raise LaunchRefused("repository_outside_worktree_layout")
    return root / source.relative_to(anchor)


def open_linked_path(row, source, target, mirrors):
    """Open just the path through a plain project's shared directory links."""
    project, dest = Path(row["project"]), Path(row["projectPath"])
    if not source.is_relative_to(project) or (project / ".git").exists():
        return False
    origin = project
    for name in source.relative_to(project).parts:
        origin, dest = origin / name, dest / name
        if dest.is_symlink():
            if dest.readlink() != origin:
                raise LaunchRefused("worktree_repository_path_occupied")
            dest.unlink()
            if dest == target:
                return True
        if str(origin) in mirrors:
            dest.mkdir(exist_ok=True)
            for child in origin.iterdir():
                link = dest / child.name
                if not os.path.lexists(link):
                    link.symlink_to(child)
        elif dest != target and dest.exists() and not dest.is_dir():
            raise LaunchRefused("worktree_repository_path_occupied")
    return False


def restore_links(row, prior, source, target):
    """Restore an original shared path only if all displaced entries are ours."""
    if prior["shared"]:
        if target.is_dir() and not target.is_symlink() and not any(target.iterdir()):
            target.rmdir()
        if not os.path.lexists(target):
            target.symlink_to(source)
        if not target.is_symlink() or target.readlink() != source:
            return False
    project, project_path = Path(row["project"]), Path(row["projectPath"])
    for name in reversed(prior["mirrors"]):
        origin = Path(name)
        dest = project_path / origin.relative_to(project)
        if dest.is_symlink():
            if dest.readlink() != origin:
                return False
            continue
        if dest.exists():
            if not dest.is_dir():
                return False
            links = list(dest.iterdir())
            if any(not x.is_symlink() or x.readlink() != origin / x.name for x in links):
                return False
            for link in links:
                link.unlink()
            dest.rmdir()
        dest.symlink_to(origin)
    return True


def loose_contents(row, exclude):
    from ._project_layout_commands import contents

    return contents({**row, "repositories": [*row["repositories"], {"root": str(exclude)}]})


def clean_expansion(prior):
    # A formerly absent parent may contain only the route to this checkout.
    # A formerly shared parent also retains exact links to all its other entries.
    source, target = Path(prior["source"]), Path(prior["root"])
    parent = Path(prior["loosePath"])
    segments = target.relative_to(parent).parts
    origin = source.parents[len(segments) - 1] if segments else source
    for name in segments:
        expected = {name}
        if str(origin) in prior["mirrors"]:
            expected.update(child.name for child in origin.iterdir())
        entries = list(parent.iterdir())
        if {child.name for child in entries} != expected or any(
            child.name != name and (not child.is_symlink() or child.readlink() != origin / child.name)
            for child in entries
        ):
            return False
        parent /= name
        origin /= name
    return True


def attach(results, record, app, cwd, source, *, check_trust=False):
    if not record or not isinstance(source, str) or not Path(source).is_absolute():
        raise LaunchRefused("invalid_worktree_repository")
    with (results / "worktree-operations.lock").open("a+b") as lease:
        fcntl.flock(lease, fcntl.LOCK_EX)
        row = json.loads(record.read_bytes())
        if row.get("state") != "bound" or row.get("thread") != app or row["cwd"] != str(cwd):
            raise LaunchRefused("worktree_selection_changed")
        layout.revision(row)
        row = with_geometry(row)
        path = Path(source)
        if path.resolve(strict=True) != path or path not in candidates(row) or not (path / ".git").exists():
            raise LaunchRefused("invalid_worktree_repository")
        if Path(layout.git(path, "rev-parse", "--show-toplevel")).resolve() != path:
            raise LaunchRefused("invalid_worktree_repository")
        if layout.git(path, "rev-parse", "--show-superproject-working-tree"):
            raise LaunchRefused("submodule_belongs_to_parent")
        if any(m["source"] == source for m in row["repositories"]):
            raise LaunchRefused("repository_already_attached")
        target = mapped_root(row, path)
        prior = row.get("addingRepository")
        if prior is not None and prior["source"] != source:
            raise LaunchRefused("previous_repository_add_unconfirmed")
        if check_trust:
            if not planned_worktree_trusted(path, target):
                raise LaunchRefused("workspace_trust_required")
        if prior is None:
            # The checked-out branch can have been renamed since this thread was created.
            existing = layout.members(row)
            current = layout.optional_git(Path(existing[0]["root"]), "symbolic-ref", "--short", "HEAD") if existing else None
            branch = current or row["branch"]
            branch_exists = layout.optional_git(path, "show-ref", "--verify", "refs/heads/" + branch) is not None
            if branch_exists:
                base = layout.git(path, "rev-parse", "--verify", "refs/heads/" + branch + "^{commit}")
            else:
                base, _ = layout.base_commit(
                    path, layout.repository_base(path, "HEAD"), row.get("startFromOrigin", True)
                )
            common = layout.git(path, "rev-parse", "--path-format=absolute", "--git-common-dir")
            # Only the exact shared source symlink may be displaced. A different
            # checkout at the expected path can never become ours by coincidence.
            if target.resolve(strict=False) not in (target, path):
                raise LaunchRefused("worktree_repository_path_occupied")
            if os.path.lexists(target) and target.resolve(strict=False) != path and (not target.is_dir() or any(target.iterdir())):
                raise LaunchRefused("worktree_repository_path_occupied")
            mirrors = []
            if path.is_relative_to(Path(row["project"])):
                origin = Path(row["project"])
                dest = Path(row["projectPath"])
                for segment in path.relative_to(origin).parts[:-1]:
                    origin, dest = origin / segment, dest / segment
                    if dest.resolve(strict=False) == origin:
                        mirrors.append(str(origin))
            prior = dict(source=source, root=str(target), common=common, base=base, branch=branch,
                         existing=branch_exists, shared=target.resolve(strict=False) == path, mirrors=mirrors)
            if expected := row.get("layoutCommand", {}).get("contentsSha256"):
                from ._project_layout_commands import contents

                if contents(row) == expected:
                    exclude = target
                    for parent in target.parents:
                        if parent == Path(row["root"]):
                            break
                        if not parent.exists() or parent.is_symlink():
                            exclude = parent
                    prior["loosePath"] = str(exclude)
                    prior["looseBefore"] = loose_contents(row, exclude)
            row["addingRepository"] = prior
            replace_file(record, json.dumps(row).encode())
        branch, base = prior["branch"], prior["base"]
        if not isinstance(branch, str) or not isinstance(base, str):
            raise LaunchRefused("worktree_selection_changed")
        member = {key: prior[key] for key in ("source", "root", "common", "base")}
        try:
            if not (target / ".git").is_file() or target.resolve(strict=False) != target:
                open_linked_path(row, path, target, prior["mirrors"])
                if target.resolve(strict=False) != target or os.path.lexists(target) and (not target.is_dir() or any(target.iterdir())):
                    raise LaunchRefused("worktree_repository_path_occupied")
                target.parent.mkdir(parents=True, exist_ok=True)
                args = ("--", str(target), branch) if prior["existing"] else ("-b", branch, "--", str(target), base)
                layout.git(path, "worktree", "add", *args, lease=lease.fileno())
            member["registration"] = layout.verify_member(member, branch)
            if check_trust and not workspace_trusted(target):
                raise LaunchRefused("workspace_trust_required")
        except (LaunchRefused, OSError, KeyError, ValueError, subprocess.CalledProcessError):
            # A possibly created worktree remains bound to this operation for
            # recovery. Never discard an existing member or recursively remove files.
            if not (target / ".git").is_file() and restore_links(row, prior, path, target):
                row.pop("addingRepository")
                replace_file(record, json.dumps(row).encode())
            raise
        row["repositories"].append(member)
        row.pop("addingRepository")
        if prior.get("looseBefore"):
            from ._project_layout_commands import contents

            try:
                if (loose_contents(row, prior["loosePath"]) == prior["looseBefore"]
                        and clean_expansion(prior)):
                    row["layoutCommand"]["contentsSha256"] = contents(row)
            except (OSError, LaunchRefused):
                pass  # An unreadable layout keeps the previous cleanup boundary.
        replace_file(record, json.dumps(row).encode())
        return target
