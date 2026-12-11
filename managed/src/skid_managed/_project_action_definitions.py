"""Local project actions. Repository declarations become executable only after import."""

from __future__ import annotations

import fcntl
import json
from hashlib import sha256
from pathlib import Path
from typing import Any
from uuid import uuid4

from ._project_layout_commands import project_json
from ._worker_review import replace_file
from .errors import LaunchRefused

_FLAGS = {"runOnWorktreeCreate": False, "async": True, "runOnSettle": False, "stopOnSettle": False}
_MAX_ACTIONS = 50


def _values(raw: object) -> dict:
    if not isinstance(raw, dict):
        raise ValueError("expected an action")
    name, command = raw.get("name"), raw.get("command")
    if not isinstance(name, str) or not name.strip() or not name.strip().isprintable():
        raise ValueError("expected a single-line action name")
    if not isinstance(command, str) or not command.strip():
        raise ValueError("expected a shell command")
    if any(not char.isprintable() and char not in "\n\t" for char in command):
        raise ValueError("unexpected control character in shell command")
    values: dict[str, Any] = {"name": name.strip(), "command": command.strip()}
    if len(json.dumps(values).encode()) > 4096:
        raise ValueError("action name and command exceed 4 KiB of JSON")
    for flag, default in _FLAGS.items():
        value = raw.get(flag, default)
        if type(value) is not bool:
            raise ValueError(f"expected a boolean for {flag}")
        values[flag] = value
    if not values["runOnWorktreeCreate"]:
        values["async"] = True
    return values


def _state_path(results: Path, project: Path) -> Path:
    key = sha256(str(project).encode()).hexdigest()
    return results / "project-actions" / (key + ".json")


def definitions(results: Path, project: Path) -> list[dict]:
    """The lifecycle and run paths read only the user's saved copies."""
    project = project.resolve(strict=True)
    try:
        saved = json.loads(_state_path(results, project).read_bytes())
    except FileNotFoundError:
        return []
    if not isinstance(saved, dict) or saved.get("project") != str(project) or not isinstance(saved.get("actions"), list):
        raise ValueError("invalid saved project actions")
    return saved["actions"]


def _inspect(project: Path, actions: list[dict]) -> dict:
    view: dict[str, Any] = {"project": str(project), "actions": actions, "available": []}
    path = project / "t3.json"
    try:
        path = path.resolve(strict=True)
        if not path.is_relative_to(project) or not path.is_file():
            raise ValueError("expected a regular project file")
        config = project_json(path.read_text(encoding="utf-8"))
        if not isinstance(config, dict):
            raise ValueError("expected a project object")
        scripts = config.get("scripts", [])
        if not isinstance(scripts, list) or len(scripts) > _MAX_ACTIONS:
            raise ValueError("expected at most 50 scripts")
        available = []
        for raw in scripts:
            values = _values(raw)
            if any(a["name"].casefold() == values["name"].casefold() or a["command"] == values["command"] for a in actions):
                continue
            ident = sha256(json.dumps(values, sort_keys=True).encode()).hexdigest()
            proposal = {"id": ident, **values}
            if proposal not in available:
                available.append(proposal)
        view["available"] = available
    except FileNotFoundError:
        pass
    except ValueError as error:
        view["problem"] = f"could not read project actions from t3.json: {error}"
    except (OSError, RuntimeError):
        view["problem"] = "could not read project actions from t3.json"
    return view


def edit(results: Path, project: Path, request: dict) -> dict:
    project = project.resolve(strict=True)
    op = request.get("op")
    if op == "inspect":
        return _inspect(project, definitions(results, project))
    if request.get("project") != str(project) or op not in ("import", "save", "remove"):
        raise LaunchRefused("project_action_target_changed")
    raw = request.get("action")
    if not isinstance(raw, dict):
        raise LaunchRefused("invalid_project_action")
    try:
        values = _values(raw)
    except ValueError as error:
        raise LaunchRefused("invalid_project_action") from error
    path = _state_path(results, project)
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    with path.with_suffix(".lock").open("a+b") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        actions = definitions(results, project)
        previous = raw if op == "remove" else request.get("previous")
        if op == "import" and previous is not None:
            raise LaunchRefused("invalid_project_action")
        if previous is not None and previous not in actions:
            raise LaunchRefused("project_action_changed")
        for flag, field in (("runOnWorktreeCreate", "setupOwner"), ("runOnSettle", "settleOwner")):
            if field not in request:
                continue
            current = next((action["id"] for action in actions if action.get(flag)), "")
            if not values[flag] or request[field] != current:
                raise LaunchRefused("project_action_hook_owner_changed")
        if op == "remove":
            actions.remove(raw)
        else:
            if op == "import" and raw not in _inspect(project, actions)["available"]:
                raise LaunchRefused("project_action_source_changed")
            ident = previous["id"] if previous is not None else str(uuid4())
            if op == "save" and raw.get("id", ident) != ident:
                raise LaunchRefused("project_action_changed")
            row = {"id": ident, **values}
            if previous is None:
                if any(all(saved[k] == v for k, v in values.items()) for saved in actions):
                    return _inspect(project, actions)
                if len(actions) >= _MAX_ACTIONS:
                    raise LaunchRefused("project_action_limit")
                actions.append(row)
            else:
                actions[actions.index(previous)] = row
            # Setup and settlement each have a single owner. A new assignment
            # releases only that role on the other saved actions.
            for other in actions:
                if other is row:
                    continue
                if row["runOnWorktreeCreate"]:
                    other["runOnWorktreeCreate"], other["async"] = False, True
                if row["runOnSettle"]:
                    other["runOnSettle"] = False
        replace_file(path, json.dumps({"project": str(project), "actions": actions}).encode())
        return _inspect(project, actions)
