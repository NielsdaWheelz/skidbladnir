"""Exact operator-approved t3.json commands for a single project and checkout."""

from __future__ import annotations

import json
import os
import re
import signal
import stat
import subprocess
from hashlib import file_digest, sha256
from pathlib import Path

from .errors import LaunchRefused


def digest(value: str) -> str:
    return sha256(value.encode()).hexdigest()


def project_json(raw):
    # Strip comments and trailing commas outside quoted JSON strings.
    quoted = r'("(?:[^"\\]|\\.)*")'
    raw = re.sub(quoted + r"|//[^\r\n]*|/\*[\s\S]*?\*/", lambda m: m[1] or " ", raw)
    raw = re.sub(quoted + r"|,(\s*[}\]])", lambda m: m[1] or m[2], raw)
    return json.loads(raw)


def configured(project: Path) -> dict[str, str]:
    try:
        config = project_json((project / "t3.json").read_text(encoding="utf-8"))
    except (FileNotFoundError, ValueError, UnicodeError):
        return {}
    section = config.get("worktreeLayout") if isinstance(config, dict) else None
    if not section:
        return {}
    if not isinstance(section, dict) or "create" not in section:
        raise LaunchRefused("invalid_project_worktree_layout")
    commands = {}
    for kind in ("create", "remove"):
        text = section.get(kind)
        if kind == "remove" and text is None:
            continue
        if (not isinstance(text, str) or not text.strip() or len(text) > 4096
                or "\x00" in text or any(0xD800 <= ord(c) <= 0xDFFF for c in text)):
            raise LaunchRefused("invalid_project_worktree_layout")
        commands[kind] = text
    return commands


def command(results: Path, project: Path, kind: str, *, permitted: bool = True) -> str | None:
    text = configured(project).get(kind)
    if text is None:
        return None
    approvals = results / "layout-approvals" / (digest(str(project)) + ".json")
    try:
        approved = json.loads(approvals.read_bytes())
    except (OSError, ValueError):
        approved = {}
    if not permitted or not isinstance(approved, dict) or approved.get(kind) != digest(text):
        raise LaunchRefused("project_worktree_layout_requires_approval")
    return text


class CommandExited(LaunchRefused):
    """The project shell returned a known nonzero exit status."""


def run(text: str, row: dict, kind: str) -> None:
    members = row["repositories"]
    paths = [member["source"] for member in members if member["source"] != row["project"]]
    env = {
        **os.environ,
        "T3_PROJECT_ROOT": row["project"],
        "T3_WORKTREE_ROOT": row["root"],
        "T3_WORKTREE_PROJECT_PATH": row["projectPath"],
        "T3_WORKTREE_BRANCH": row["branch"],
        "T3_WORKTREE_BASE": (row.get("baseRef") or "") if kind == "create" else "",
        "T3_WORKTREE_REPOSITORIES": "\n".join(paths),
    }
    # The command runs at the selected project, independent of the caller's
    # git worktree and index. The worker owns the checkout lock. A background
    # task started by the approved command must never inherit that lock.
    for key in ("GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"):
        env.pop(key, None)
    with subprocess.Popen(
        ["/bin/sh", "-c", text],
        cwd=row["project"],
        env=env,
        stdin=subprocess.DEVNULL,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        start_new_session=True,
    ) as proc:
        try:
            status = proc.wait(timeout=600)
        except subprocess.TimeoutExpired:
            os.killpg(proc.pid, signal.SIGKILL)
            proc.wait()
            raise LaunchRefused("project_worktree_layout_timed_out") from None
    if status > 0 and kind == "create":
        # The shell may have exited while its background children are still writing.
        # Signal zero only checks for survivors in this invocation's process group.
        try:
            os.killpg(proc.pid, 0)
        except ProcessLookupError:
            raise CommandExited("project_worktree_layout_failed") from None
        except OSError:
            pass
    if status:
        raise LaunchRefused("project_worktree_layout_failed")


def contents(row: dict) -> str:
    """Hash loose generated files. Never follow links into the source project."""
    root = Path(row["root"])
    checkouts = {Path(m["root"]) for m in row["repositories"]}
    entries = []

    def walk(path: Path) -> None:
        if path in checkouts:
            return
        info = path.lstat()
        mode = info.st_mode
        value = ""
        if stat.S_ISLNK(mode):
            value = os.readlink(path)
        elif stat.S_ISREG(mode):
            with path.open("rb") as file:
                value = file_digest(file, "sha256").hexdigest()
        elif stat.S_ISDIR(mode):
            for name in sorted(path.iterdir()):
                walk(name)
        else:
            # Identify generated sockets and FIFOs without opening them.
            value = f"{info.st_dev}:{info.st_ino}:{info.st_rdev}:{info.st_ctime_ns}"
        entries.append([str(path.relative_to(root)), mode, value])

    walk(root)
    return digest(json.dumps(entries, ensure_ascii=True))
