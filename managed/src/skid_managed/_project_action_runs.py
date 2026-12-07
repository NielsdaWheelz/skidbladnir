"""Launch only locally activated action snapshots into dedicated, ordinary host PTYs."""

from __future__ import annotations

import base64
import fcntl
import json
import os
import re
import shlex
import subprocess
import sys
import time
from pathlib import Path
from uuid import NAMESPACE_URL, UUID, uuid5

from . import _project_action_definitions as saved
from . import _worktree_layout as layout
from . import _worktrees
from ._worker_review import replace_file
from .errors import LaunchRefused


def _b64(value: str) -> str:
    return base64.urlsafe_b64encode(value.encode()).decode().rstrip("=")


def _host() -> dict:
    host = json.loads(os.environ["SKID_PROJECT_TERMINAL"])
    if not all(os.path.isabs(host[k]) for k in ("tmux", "helper", "shell")):
        raise LaunchRefused("project_terminal_unavailable")
    return host


def _tmux(host: dict, *args, check=True):
    return subprocess.run(
        [host["tmux"], "-N", "-L", host["namespace"] or "default", *args],
        capture_output=True,
        text=True,
        check=check,
        timeout=8,
    )


def _public(path: Path, row: dict) -> dict:
    result = {k: row[k] for k in ("id", "name", "state", "terminal")}
    try:
        code = int(path.with_suffix(".exit").read_text())
    except FileNotFoundError:
        return result
    return {**result, "state": "succeeded" if code == 0 else "failed", "exitCode": code}


def start(
    results: Path,
    thread: str,
    project: Path,
    cwd: Path,
    worktree: bool,
    ident: str,
    action: dict,
    trigger: str,
) -> dict:
    if str(UUID(ident)) != ident:
        raise LaunchRefused("invalid_project_run")
    directory = results / "project-runs" / thread
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    path = directory / (ident + ".json")
    identity = dict(id=ident, project=str(project), cwd=str(cwd), action=action, trigger=trigger)
    with path.with_suffix(".lock").open("a+b") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if path.exists():
            prior = json.loads(path.read_bytes())
            if any(prior[k] != v for k, v in identity.items()):
                raise LaunchRefused("project_run_id_conflict")
            return _public(path, prior)
        if action not in saved.definitions(results, project):
            raise LaunchRefused("project_action_changed")
        host = _host()
        terminal = "action-" + ident
        row = {**identity, "terminal": terminal, "name": action["name"], "state": "starting"}
        # Keep the exact selected shell source out of tmux format strings and argv.
        script = path.with_suffix(".sh")
        replace_file(script, action["command"].encode())
        quote = shlex.quote
        status = path.with_suffix(".exit")
        cmd = "export T3CODE_PROJECT_ROOT=" + quote(str(project)) + "\n"
        cmd += (
            "export T3CODE_WORKTREE_PATH=" + quote(str(cwd)) + "\n"
            if worktree
            else "unset T3CODE_WORKTREE_PATH\n"
        )
        cmd += "( builtin source " + quote(str(script)) + " )\n_skid_action_status=$?\n"
        tmp = quote(str(status) + ".tmp")
        cmd += (
            "printf '%d\\n' \"$_skid_action_status\" >"
            + tmp
            + " && /bin/mv "
            + tmp
            + " "
            + quote(str(status))
            + "\n"
        )
        if trigger in ("setup", "settle"):
            cmd += 'if [ "$_skid_action_status" = 0 ]; then exit 0; fi\n'
        cmd += 'printf "\\nproject action exited %s\\n" "$_skid_action_status"'
        replace_file(path, json.dumps(row).encode())
        # The worker inherits the gateway's admitted tmux lifetime. A replacement
        # server on the same socket cannot receive this launch.
        argv = [
            "new-session",
            "-dP",
            "-F",
            "#{session_id}|#{pane_id}|#{pid}|#{start_time}",
            "-s",
            terminal,
            "-c",
            str(cwd).replace("#", "##"),
            "-e",
            "SKID_PROJECT_RUN=" + ident,
            "--",
            host["helper"],
            "terminal-own",
            host["tmux"],
            host["raw"],
            ident,
            _b64(str(cwd)),
            _b64(host["shell"]),
            _b64(cmd),
        ]
        launch = shlex.join(argv) + " ; set-option -p -t =" + terminal + ": remain-on-exit off"
        tm = _tmux(
            host,
            "if-shell",
            "-F",
            host["guard"],
            launch,
            "display-message -p -l changed",
            check=False,
        )
        if tm.returncode != 0 or not re.fullmatch(r"\$\d+\|%\d+\|\d+\|\d+", tm.stdout.strip()):
            # A lost answer may follow dispatch. Never start a second terminal on retry.
            row["state"] = "unconfirmed"
        else:
            row["session"], row["pane"], row["server"], row["serverStart"] = (
                tm.stdout.strip().split("|")
            )
            row["state"] = "started"
        replace_file(path, json.dumps(row).encode())
        return _public(path, row)


def setup(results: Path, record: Path, thread: str) -> None:
    row = json.loads(record.read_bytes())
    if row["state"] != "allocated":
        return
    if previous := row.get("setupScript"):
        if previous["status"] == "failed":
            raise LaunchRefused("project_setup_failed", retained_root=Path(row["root"]))
        return
    if row.get("skipProjectSetup"):
        status = {"status": "skipped"}
    else:
        project, cwd = Path(row["project"]), Path(row["cwd"])
        actions = saved.definitions(results, project)
        action = next((s for s in actions if s["runOnWorktreeCreate"]), None)
        if action is None:
            return
        ident = str(uuid5(NAMESPACE_URL, "skid-project-setup:" + row["launchId"]))
        run = start(results, thread, project, cwd, True, ident, action, "setup")
        status = {"status": "started", "scriptName": action["name"], "terminalId": run["terminal"]}
        if run["state"] in ("starting", "unconfirmed"):
            status.update(status="failed", detail="setup terminal launch unconfirmed")
        elif not action["async"]:
            path = results / "project-runs" / thread / (ident + ".json")
            receipt = json.loads(path.read_bytes())
            while run["state"] == "started" and "exitCode" not in run:
                if _tmux(
                    _host(), "has-session", "-t", "=" + run["terminal"], check=False
                ).returncode:
                    run = _public(path, receipt)
                    break
                time.sleep(0.15)
                run = _public(path, receipt)
            if run.get("exitCode") != 0:
                status["status"] = "failed"
                status["detail"] = "setup exited " + str(
                    run.get("exitCode", "without a confirmed status")
                )
    row["setupScript"] = status
    replace_file(record, json.dumps(row).encode())
    if status["status"] == "failed":
        raise LaunchRefused("project_setup_failed", retained_root=Path(row["root"]))


def busy(results: Path, thread: str) -> bool:
    # A manual action may already have exited while its interactive shell is
    # running a different child. Probe the live raw PTY, not the first exit file.
    host = _host()
    outer = _tmux(
        host,
        "list-panes",
        "-a",
        "-F",
        "#{SKID_PROJECT_RUN}|#{pane_id}|#{pid}|#{start_time}",
        check=False,
    )
    if outer.returncode:
        if "no server running" in outer.stderr or "No such file or directory" in outer.stderr:
            return False
        raise LaunchRefused("project_terminal_unavailable")
    owned = {}
    for line in outer.stdout.splitlines():
        ident, pane, server, stamp = line.rsplit("|", 3)
        if not re.fullmatch(r"[0-9a-f-]{36}", ident):
            continue
        path = results / "project-runs" / thread / (ident + ".json")
        if not path.is_file():
            continue
        row = json.loads(path.read_bytes())
        if not row["action"]["stopOnSettle"] and (
            row.get("pane", pane),
            row.get("server", server),
            row.get("serverStart", stamp),
        ) == (pane, server, stamp):
            owned[ident] = pane
    if not owned:
        return False
    inner = _tmux(
        {**host, "namespace": host["raw"]},
        "list-panes",
        "-a",
        "-F",
        "#{session_name}|#{SKID_RAW_PANE}|#{pane_pid}",
        check=False,
    )
    if inner.returncode:
        return True  # The anchor may still be starting.
    roots = set()
    for line in inner.stdout.splitlines():
        ident, pane, pid = line.rsplit("|", 2)
        if owned.get(ident) == pane:
            roots.add(int(pid))
    if len(roots) != len(owned):
        return True
    # A job can outlive the shell subshell that started it while still owning this PTY.
    # Read numeric relationships and terminal names only.
    table = subprocess.run(
        ["ps", "-A", "-o", "pid=,ppid=,tty="], capture_output=True, text=True, check=True, timeout=8
    ).stdout
    processes = [
        (int(pid), int(ppid), tty)
        for pid, ppid, tty in (line.split() for line in table.splitlines())
    ]
    terminals = {tty for pid, _, tty in processes if pid in roots and tty not in ("?", "??", "-")}
    return any(
        parent in roots or (pid not in roots and tty in terminals) for pid, parent, tty in processes
    )


def settlement_selection(results: Path, owner: dict) -> dict:
    # Captured under the lifecycle transaction and host gate, even when empty.
    # A replay may finish this transition but cannot choose new actions or terminals.
    thread, cwd = owner["thread"], Path(owner["cwd"])
    stop = []
    for path in (results / "project-runs" / thread).glob("*.json"):
        row = json.loads(path.read_bytes())
        if row["action"]["stopOnSettle"] and row.get("pane") and row["state"] != "closed":
            stop.append(row["id"])
    if record := _worktrees.attached_record(results, thread, cwd):
        row = json.loads(record.read_bytes())
        if not cwd.is_dir() or not Path(row["project"]).is_dir():
            return {"stop": stop}
        action = next(
            (a for a in saved.definitions(results, Path(row["project"])) if a["runOnSettle"]),
            None,
        )
        if action:
            return {
                "stop": stop,
                "action": action,
                "checkout": row["launchId"],
                "cwd": str(cwd),
                "project": row["project"],
            }
    return {"stop": stop}


def settle(results: Path, thread: str, cwd: Path, request: dict) -> dict:
    from ._app_lifecycle import _saved_state

    state = _saved_state(results, request["environment"], thread)
    plan = state.get("projectSettlement", {})
    if state.get("settledAt") != request["settledAt"] or plan.get("id") != request["id"]:
        return {}
    for ident in plan["stop"]:
        path = results / "project-runs" / thread / (ident + ".json")
        row = json.loads(path.read_bytes())
        if row["state"] == "closed":
            continue
        # Atomic target guard. The next pane on a restarted server can reuse its numeric id.
        guard = (
            "#{&&:#{==:#{SKID_PROJECT_RUN},"
            + row["id"]
            + "},#{&&:#{==:#{pid},"
            + row["server"]
            + "},#{==:#{start_time},"
            + row["serverStart"]
            + "}}}"
        )
        host = _host()
        exists = _tmux(host, "display-message", "-p", "-t", row["pane"], "#{pane_id}", check=False)
        if exists.stdout.strip() == row["pane"]:
            _tmux(
                host, "if-shell", "-F", "-t", row["pane"], guard, "kill-pane -t " + row["pane"], ""
            )
        row["state"] = "closed"
        replace_file(path, json.dumps(row).encode())
    action = plan.get("action")
    if (
        not action
        or plan["cwd"] != str(cwd)
        or not cwd.is_dir()
        or not Path(plan["project"]).is_dir()
    ):
        return {}
    record = _worktrees.attached_record(results, thread, cwd)
    if record is None:
        return {}
    row = json.loads(record.read_bytes())
    if row["launchId"] != plan["checkout"] or row["project"] != plan["project"]:
        return {}
    try:
        layout.revision(row)
    except (FileNotFoundError, LaunchRefused, subprocess.CalledProcessError):
        # An old settlement does not own a removed or replaced checkout.
        return {}
    project = Path(row["project"])
    if action not in saved.definitions(results, project):
        return {}
    ident = str(uuid5(NAMESPACE_URL, "skid-project-settle:" + thread + ":" + request["id"]))
    return start(results, thread, project, cwd, True, ident, action, "settle")


def dispatch(results: Path, thread: str, cwd: Path, op: str, request: dict) -> dict | bool:
    if op == "busy":
        return busy(results, thread)
    if op == "settled":
        return settle(results, thread, cwd, request)
    record = _worktrees.attached_record(results, thread, cwd)
    row = json.loads(record.read_bytes()) if record else None
    if row:
        layout.revision(row)
        project = Path(row["project"])
        target = cwd
    else:
        project, _, _ = layout.project_for_layout(cwd)
        target = project
    if op == "run":
        if request.get("project") != str(project) or request.get("cwd") != str(target):
            raise LaunchRefused("project_action_target_changed")
        run = start(
            results, thread, project, target, bool(row), request["id"], request["action"], "manual"
        )
        view = saved.edit(results, project, {"op": "inspect"})
        view["run"] = run
    else:
        view = saved.edit(results, project, {**request, "op": op})
    return {**view, "cwd": str(target)}


def main(argv):
    results, thread, cwd, op = argv
    try:
        view = dispatch(Path(results), thread, Path(cwd), op, json.load(sys.stdin))
    except (LaunchRefused, ValueError, FileNotFoundError) as error:
        print(str(error), file=sys.stderr)
        raise SystemExit(2) from None
    print(json.dumps(view))
