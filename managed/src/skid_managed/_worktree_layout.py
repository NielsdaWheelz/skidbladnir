"""The selected project's layout inside one isolated thread folder.

Ported from T3 Tools Inc., TaskFolders.ts, WorkspaceFolders.ts and schemaJson.ts at
bc0f04da94f64b5e487c598761a43b4cf06b2ac9. MIT, see LICENSE.t3.
"""

from __future__ import annotations

import json
import os
import subprocess
from dataclasses import dataclass
from hashlib import sha256
from pathlib import Path
from typing import Any, NotRequired, TypedDict

from . import _project_layout_commands as commands
from . import _worktree_submodules
from ._project_layout_commands import project_json
from .errors import LaunchRefused


def git(cwd: Path, *args: str, lease: int | None = None,
        index_file: Path | None = None, timeout: float | None = None, stdin_text: str | None = None) -> str:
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
    if index_file is not None:
        env["GIT_INDEX_FILE"] = str(index_file)
    return subprocess.run(
        ["git", "-c", "core.hooksPath=/dev/null", "-C", str(cwd), *args],
        env=env,
        stdin=subprocess.DEVNULL if stdin_text is None else None,
        input=stdin_text,
        capture_output=True,
        timeout=timeout,
        text=True,
        check=True,
        pass_fds=() if lease is None else (lease,),
    ).stdout.removesuffix("\n")


def optional_git(cwd, *args):
    try:
        return git(cwd, *args)
    except subprocess.CalledProcessError:
        return None


def stamp(root: Path, marker: Path) -> str:
    tree, link = root.stat(), marker.lstat()
    return f"{tree.st_dev:x}:{tree.st_ino:x}:{link.st_dev:x}:{link.st_ino:x}"


def discover(project):
    try:
        config = project_json((project / "t3.json").read_text())
    except (FileNotFoundError, ValueError):
        config = {}
    excludes = config.get("ignoreRepositories") if isinstance(config, dict) else None
    ignored = {
        (project / entry).resolve()
        for entry in (excludes if isinstance(excludes, list) else [])
        if isinstance(entry, str)
    }
    found = []
    workspace = next(iter(sorted(project.glob("*.code-workspace"))), None)
    if workspace is not None and workspace.is_file():
        try:
            settings = project_json(workspace.read_text())
        except (OSError, ValueError):
            settings = {}
        folders = settings.get("folders") if isinstance(settings, dict) else None
        for item in folders if isinstance(folders, list) else []:
            if (
                isinstance(item, dict)
                and isinstance(label := item.get("path"), str)
                and label.strip()
            ):
                path = (project / label.strip()).resolve()
                if path != project and path.is_relative_to(project) and (path / ".git").is_dir():
                    found.append(path)

    def scan(directory, depth):
        for path in sorted(directory.iterdir()):
            if (
                path.name.startswith(".")
                or path.name == "node_modules"
                or path.is_symlink()
                or not path.is_dir()
            ):
                continue
            if any(path.is_relative_to(ignore) for ignore in ignored):
                continue
            if (path / ".git").is_dir():
                found.append(path)
            elif depth and not (path / ".git").exists():
                scan(path, depth - 1)

    scan(project, 1)
    # A submodule follows its parent, even in the older .git directory layout.
    if (project / ".gitmodules").is_file():
        entries = optional_git(
            project,
            "config",
            "-z",
            "--file",
            ".gitmodules",
            "--get-regexp",
            r"^submodule\..*\.path$",
        )
        ignored.update(
            (project / entry.partition("\n")[2]).resolve()
            for entry in (entries or "").split("\0")
            if entry
        )
    return [p for p in dict.fromkeys(found) if not any(p.is_relative_to(skip) for skip in ignored)][
        :128
    ]


def base_commit(repo, ref, from_origin, *, inspect=False):
    def local():
        resolve = optional_git if inspect else git
        return resolve(repo, "rev-parse", "--verify", "--end-of-options", ref + "^{commit}"), False

    if not from_origin:
        return local()
    remotes = git(repo, "remote").splitlines()
    remote, branch = "origin", ref.removeprefix("refs/heads/")
    local_ref = "refs/heads/" + branch
    branches = git(
        repo,
        "for-each-ref",
        "--format=%(refname)%09%(upstream:remotename)%09%(upstream:remoteref)",
        local_ref,
    )
    local_row = next(
        (row.split("\t") for row in branches.splitlines() if row.startswith(local_ref + "\t")), None
    )
    if local_row and local_row[1] in remotes and local_row[2].startswith("refs/heads/"):
        remote, branch = local_row[1], local_row[2].removeprefix("refs/heads/")
    elif not local_row:
        for name in sorted(remotes, key=len, reverse=True):
            short_ref = ref.removeprefix("refs/remotes/")
            if short_ref.startswith(name + "/"):
                remote, branch = name, short_ref.removeprefix(name + "/")
                break
    if (
        remote not in remotes
        or branch == "HEAD"
        or optional_git(repo, "check-ref-format", "refs/heads/" + branch) is None
    ):
        return local()
    # An unpublished branch has no remote base. A transport error is a refusal.
    remote_ref = "refs/heads/" + branch
    advertised = git(repo, "ls-remote", "--refs", "--", remote, remote_ref)
    if not advertised:
        return local()
    tracking = "refs/remotes/" + remote + "/" + branch
    git(repo, "fetch", "--no-tags", "--", remote, "+" + remote_ref + ":" + tracking)
    return git(repo, "rev-parse", "--verify", tracking + "^{commit}"), True


def project_head(cwd):
    if not (cwd / ".git").exists() or optional_git(cwd, "rev-parse", "--show-toplevel") != str(cwd):
        return None
    return optional_git(cwd, "rev-parse", "--verify", "HEAD^{commit}")


def repository_base(repo, preferred):
    branch = preferred.removeprefix("refs/heads/").removeprefix("origin/")
    default = optional_git(repo, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
    for name in dict.fromkeys((branch, (default or "").removeprefix("origin/"))):
        if name and name != "HEAD":
            for prefix, ref in (("refs/heads/", name), ("refs/remotes/origin/", "origin/" + name)):
                if optional_git(
                    repo, "rev-parse", "--verify", "--end-of-options", prefix + name + "^{commit}"
                ):
                    return ref
    return optional_git(repo, "symbolic-ref", "--short", "HEAD") or "HEAD"


def project_for_layout(source, selection=None, tracked_roots=(), require_current_branch=False):
    top = optional_git(source, "rev-parse", "--show-toplevel")
    project = Path(top).resolve() if top else source
    tracked = discover(source)
    if project != source:
        try:
            declared = bool(commands.configured(source))
        except LaunchRefused:
            declared = True
        # Treat an independent nested project like a folder of repositories.
        # A tracked subdirectory remains isolated with its enclosing checkout.
        if (declared or tracked or selection) and not git(source, "ls-files", "--", ".") and not optional_git(
            source, "ls-tree", "-r", "--name-only", "HEAD", "--", "."
        ):
            return source, False, tracked
        if not (tracked or tracked_roots or require_current_branch):
            tracked = discover(project)
    return project, bool(top), tracked


def inspect_commands(cwd):
    source = Path(cwd).resolve(strict=True)
    project, _, _ = project_for_layout(source)
    view: dict[str, Any] = {"project": str(project), "commands": []}
    try:
        for kind, text in commands.configured(project).items():
            view["commands"].append(dict(kind=kind, command=text, sha256=commands.digest(text), approved=False))
    except LaunchRefused as error:
        view["problem"] = error.code
    return view


def default_repositories(tracked, active=()):
    return tracked if len(tracked) <= 8 else list(active)


def worktree_container(results: Path, project: Path) -> Path:
    return results.parent / "worktrees" / project.name


def worktree_sources(source, selection, tracked_roots=(), require_current_branch=False):
    project, top, tracked = project_for_layout(source, selection, tracked_roots, require_current_branch)
    active = list(map(Path, tracked_roots))
    for external in active:
        if (
            not external.is_absolute()
            or external.resolve(strict=True) != external
            or project.is_relative_to(external)
            or not (external / ".git").is_dir()
        ):
            raise LaunchRefused("invalid_worktree_repository")
        if external not in tracked:
            tracked.append(external)
    # A handoff's existing additional directories are explicit selections.
    # Only automatically discovered repositories use the eight-repo cutoff.
    selected = (
        default_repositories(tracked, active)
        if selection is None
        else list(map(Path, selection))
    )
    for p in selected:
        if (
            not p.is_absolute()
            or p.resolve(strict=True) != p
            or p == project
            or project.is_relative_to(p)
            or not (p / ".git").is_dir()
        ):
            raise LaunchRefused("invalid_worktree_repository")
        if p.is_relative_to(project) and p not in tracked:
            raise LaunchRefused("invalid_worktree_repository")
    sources = [project] if top else []
    for repo in sorted(set(selected), key=lambda p: (len(p.parts), p)):
        if optional_git(repo, "rev-parse", "--verify", "HEAD^{commit}"):
            sources.append(repo)
        elif repo in active or selection is not None:
            raise LaunchRefused("worktree_repository_has_no_commit")
    return project, top, tracked, selected, sources


@dataclass(frozen=True)
class WorktreeShape:
    source: Path
    project: Path
    git: bool
    requested: tuple[Path, ...] | None
    tracked: tuple[Path, ...]
    selected: tuple[Path, ...]
    sources: tuple[Path, ...]
    root: Path
    anchor: Path

    @property
    def cwd(self) -> Path:
        return self.root / self.source.relative_to(self.anchor)

    def proof(self) -> str:
        return sha256(json.dumps([
            str(self.source), str(self.project), str(self.root), str(self.cwd),
            None if self.requested is None else list(map(str, self.requested)),
            *[list(map(str, values)) for values in (self.tracked, self.selected, self.sources)],
        ]).encode()).hexdigest()


def worktree_shape(results, source, selection, layout_id, tracked_roots=(), require_current_branch=False):
    project, top, tracked, selected, sources = worktree_sources(source, selection, tracked_roots, require_current_branch)
    root = (worktree_container(results, project).resolve() / layout_id)
    if root.is_relative_to(project):
        raise LaunchRefused("worktree_inside_source")
    anchor = Path(os.path.commonpath([project, *tracked, *selected]))
    return WorktreeShape(
        source, project, top, None if selection is None else tuple(selection),
        tuple(tracked), tuple(selected), tuple(sources), root, anchor,
    )


def plan(
    results,
    source,
    selection,
    branch,
    base_ref,
    start_from_origin,
    launch_id,
    tracked_roots,
    require_current_branch,
    project_commands=True,
    *,
    delegation=None,
    check_trust=False,
    trusted_layout: tuple[str, str] | None = None,
):
    shape = worktree_shape(results, source, selection, trusted_layout[0] if trusted_layout else launch_id,
                           tracked_roots, require_current_branch)
    project, top, tracked, selected, sources = shape.project, shape.git, shape.tracked, shape.selected, shape.sources
    root, cwd, anchor = shape.root, shape.cwd, shape.anchor
    if os.path.lexists(root) or trusted_layout and (
        top or not check_trust or shape.proof() != trusted_layout[1]
    ):
        raise LaunchRefused("worktree_selection_changed")
    project_base = (delegation or {}).get("baseOid")
    if project_base and not top:
        raise LaunchRefused("parent_checkout_commit_unavailable")
    create = commands.command(results, project, "create", permitted=project_commands)
    if not top and not tracked and not selected and create is None:
        raise LaunchRefused("worktree_setup_required")
    if check_trust:
        from ._claude_trust import require_worktree_trust

        # Even base selection can fetch from a repository's configured remote.
        require_worktree_trust(source, cwd, sources, plain=not top, exact=trusted_layout is not None)
    if (
        git(project, "check-ref-format", "refs/heads/" + branch)
        or branch.startswith("-")
        or branch == "HEAD"
    ):
        raise LaunchRefused("invalid_worktree_branch")
    local_branch = (optional_git(project, "symbolic-ref", "--short", "HEAD") if top else "") or ""
    if require_current_branch and top and not base_ref and not local_branch:
        raise LaunchRefused("worktree_base_required")
    preferred = base_ref or local_branch or "HEAD"
    members = []
    started_from_origin = False
    for repo in sources:
        ref = (project_base or preferred) if repo == project else repository_base(repo, preferred)
        base, remote = base_commit(repo, ref, start_from_origin and create is None)
        started_from_origin |= remote
        members.append(
            dict(
                source=str(repo),
                root=str(root / repo.relative_to(anchor)),
                common=git(repo, "rev-parse", "--path-format=absolute", "--git-common-dir"),
                base=base,
            )
        )

    if delegation and not top and not members and create is None:
        raise LaunchRefused("delegated_worktree_needs_repository")

    def collides(existing, candidate):
        return (
            existing == candidate
            or existing.startswith(candidate + "/")
            or candidate.startswith(existing + "/")
        )

    names = {
        m["source"]: git(
            Path(m["source"]), "for-each-ref", "--format=%(refname:strip=2)", "refs/heads"
        ).splitlines()
        for m in members
    }
    if any(collides(name, branch) for name in names.get(str(project), [])):
        raise LaunchRefused("worktree_branch_exists")
    occupied = set(name for values in names.values() for name in values)
    if any(branch.startswith(x + "/") for x in occupied):
        if branch == "skid/" + launch_id:
            branch = "skid-" + launch_id
        else:
            raise LaunchRefused("worktree_branch_exists")
    proposed = branch
    for suffix in range(2, 102):
        if not any(collides(name, branch) for name in occupied):
            break
        branch = f"{proposed}-{suffix}"
    else:
        raise LaunchRefused("worktree_branch_exists")
    return dict(
        root=str(root),
        cwd=str(cwd),
        project=str(project),
        chosenBaseRef=preferred,
        startedFromOrigin=started_from_origin,
        projectPath=str(root / project.relative_to(anchor)),
        branch=branch,
        tracked=list(map(str, tracked)),
        repositories=members,
        **({"layoutCommand": {"create": {"sha256": commands.digest(create), "state": "ready"}}} if create else {}),
        common=members[0]["common"] if members else "",
        base=members[0]["base"] if members else "",
    )


def link_plain(source, target, tracked):
    target.mkdir(parents=True, exist_ok=True)
    for entry in source.iterdir():
        dest = target / entry.name
        if entry.name == ".git" or entry in tracked:
            continue
        if any(p.is_relative_to(entry) for p in tracked):
            if dest.is_symlink():
                raise LaunchRefused("worktree_selection_changed")
            link_plain(entry, dest, tracked)
        elif not os.path.lexists(dest):
            dest.symlink_to(entry)
        elif not dest.is_symlink() or dest.readlink() != entry:
            raise LaunchRefused("worktree_selection_changed")


class CheckoutMember(TypedDict):
    source: str
    root: str
    common: str
    base: str
    registration: NotRequired[str]


def members(row: dict[str, Any]) -> list[CheckoutMember]:
    repositories = row.get("repositories")
    if not isinstance(repositories, list) or not all(
        isinstance(row.get(key), str) and row[key] for key in ("project", "projectPath", "branch")
    ):
        raise LaunchRefused("worktree_selection_changed")
    fields = ["source", "root", "common", "base"]
    if row["state"] in ("allocated", "bound"):
        fields.append("registration")
    for member in repositories:
        if not isinstance(member, dict) or not all(
            isinstance(member.get(key), str) and member[key] for key in fields
        ):
            raise LaunchRefused("worktree_selection_changed")
    return repositories


def registration(row):
    root = Path(row["root"])
    return stamp(root, root / ".git" if any(m["root"] == str(root) for m in members(row)) else root)


def verify_member(m, branch=None, *, adopting=False):
    root = Path(m["root"])
    if (
        root.resolve(strict=True) != root
        or not (root / ".git").is_file()
        or git(root, "rev-parse", "--path-format=absolute", "--git-common-dir") != m["common"]
        or Path(git(root, "rev-parse", "--show-toplevel")).resolve() != root
    ):
        raise LaunchRefused("worktree_selection_changed")
    actual = stamp(root, root / ".git")
    if m.get("registration") and m["registration"] != actual:
        raise LaunchRefused("worktree_selection_changed")
    if branch is not None and (
        git(root, "symbolic-ref", "--short", "HEAD") != branch
        or git(root, "rev-parse", "HEAD") != m["base"]
    ):
        raise LaunchRefused("worktree_selection_changed")
    if adopting:
        admin = Path(git(root, "rev-parse", "--absolute-git-dir"))
        if (admin / "locked").exists() or git(
            root, "status", "--porcelain", "--untracked-files=no"
        ):
            raise LaunchRefused("worktree_checkout_incomplete")
    return actual


def initialize_submodules(root, lease):
    if optional_git(root, "cat-file", "-e", "HEAD:.gitmodules") is None:
        return
    config = optional_git(root, "show", "HEAD:t3.json")
    try:
        settings = project_json(config) if config else {}
    except ValueError:
        settings = {}
    mode = settings.get("worktreeSubmodules") if isinstance(settings, dict) else None
    if mode == "none":
        return
    args = ["submodule", "update", "--init"]
    if mode != "top-level":
        args.append("--recursive")
    try:
        git(root, *args, lease=lease)
    except subprocess.CalledProcessError as error:
        raise LaunchRefused("worktree_submodule_setup_failed") from error


def revision(row):
    if registration(row) != row["registration"]:
        raise LaunchRefused("worktree_selection_changed")
    heads = []
    checkouts = members(row)
    for m in checkouts:
        verify_member(m, row["branch"] if row["state"] == "allocated" else None)
        heads.append(git(Path(m["root"]), "rev-parse", "--verify", "HEAD"))
    if len(heads) == 1 and checkouts[0]["root"] == row["root"]:
        return heads[0]
    return sha256(json.dumps(heads).encode()).hexdigest()


def _member_removal(row, m, checkouts, allocating, checkpoint_refs):
    """Return the exact git removal flags or None when user state must stay."""
    root = Path(m["root"])
    verify_member(m, row["branch"] if allocating else None)
    admin = Path(git(root, "rev-parse", "--absolute-git-dir"))
    if (admin / "locked").exists():
        return None
    if any(mark and (mark[0].islower() or mark[0] == "S")
           for mark in git(root, "ls-files", "-v", "-z").split("\0")):
        return None
    # The main repository keeps shared refs, but git deletes the linked
    # checkout's private refs and HEAD reflog along with its admin directory.
    if git(root, "for-each-ref", "--format=%(refname)", "refs/worktree/", "refs/bisect/", "refs/rewritten/"):
        return None
    heads = list(dict.fromkeys(git(root, "reflog", "show", "--format=%H", "HEAD").splitlines()))
    for offset in range(0, len(heads), 256):
        if git(root, "rev-list", "--max-count=1", *heads[offset:offset + 256], "--not", "--all"):
            return None
    flags = ()
    modules = admin / "modules"
    if os.path.lexists(modules):
        # Only the confirmed bound checkout can authorize forced git removal.
        if row.get("state") != "bound" or not _worktree_submodules.removable(root, Path(m["source"]), modules, git, checkpoint_refs):
            return None
        flags = ("--force",)
    # A nested checkout is removed before its parent. Exclude just those
    # paths when checking the parent's untracked and ignored files.
    nested = [
        str(Path(n["root"]).relative_to(root))
        for n in checkouts
        if n != m and Path(n["root"]).is_relative_to(root)
    ]
    if git(
        root,
        "status",
        "--porcelain",
        "--ignore-submodules=none",
        "--untracked-files=all",
        "--ignored",
        "--",
        ".",
        *[":(exclude,literal)" + p for p in nested],
    ) or not git(root, "for-each-ref", "--contains=HEAD", "--format=%(refname)", "refs/heads/"):
        return None
    return flags


def removable(row, *, allocating=False, project_teardown=False, missing_ok=False, checkpoint_refs=frozenset()):
    """Check the whole folder before removing any part, including files outside git."""
    if row.get("addingRepository"):
        return False
    checkouts = members(row)
    for m in checkouts:
        root = Path(m["root"])
        if not root.exists() and (missing_ok or allocating and not m.get("registration")):
            continue
        if _member_removal(row, m, checkouts, allocating, checkpoint_refs) is None:
            return False
    roots = {Path(m["root"]) for m in checkouts}
    base = Path(row["root"])
    if project_teardown:
        return commands.contents(row) == row["layoutCommand"]["contentsSha256"]
    if base in roots:
        return True
    cwd = Path(row["projectPath"])
    project = Path(row["project"])

    expected_dirs = {base, cwd}
    for child in [
        *roots,
        *(
            cwd / Path(p).relative_to(project)
            for p in row.get("tracked", [])
            if Path(p).is_relative_to(project)
        ),
    ]:
        expected_dirs.update(p for p in child.parents if p.is_relative_to(base))
    expected_dirs.update(p for p in cwd.parents if p.is_relative_to(base))

    def clean(path):
        if path.is_symlink():
            return path.is_relative_to(cwd) and path.readlink() == project / path.relative_to(cwd)
        if path in roots:
            return True
        if path not in expected_dirs or not path.is_dir():
            return False
        return all(clean(x) for x in path.iterdir())

    return not base.exists() or clean(base)


def remove(row, lease, *, checkpoint_refs=frozenset()):
    checkouts = members(row)
    for member in reversed(checkouts):
        root = Path(member["root"])
        flags = ()
        if root.exists():
            flags = _member_removal(row, member, checkouts, row["state"] in ("allocating", "allocated"), checkpoint_refs)
            if flags is None:
                raise LaunchRefused("checkout_retained")
        if root.exists() or (
            row.get("layoutCommand")
            and "worktree " + str(root) in git(Path(member["source"]), "worktree", "list", "--porcelain", "-z").split("\0")
        ):
            git(Path(member["source"]), "worktree", "remove", *flags, "--", str(root), lease=lease)
    root = Path(row["root"])
    if root.exists():
        # Only remove links which were generated by link_plain. rmdir preserves
        # anything created between the contents check and this traversal.
        cwd, project = Path(row["projectPath"]), Path(row["project"])
        for entry in sorted(root.rglob("*"), key=lambda p: -len(p.parts)):
            if (
                entry.is_symlink()
                and entry.is_relative_to(cwd)
                and entry.readlink() == project / entry.relative_to(cwd)
            ):
                entry.unlink()
            elif entry.is_dir() and not entry.is_symlink():
                entry.rmdir()
        root.rmdir()
