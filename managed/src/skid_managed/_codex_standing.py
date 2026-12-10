"""Worker-local approvals for verified root-thread command and file callbacks."""

from __future__ import annotations

import json
import shlex
from collections.abc import Iterator
from dataclasses import dataclass
from pathlib import Path
from typing import Any, BinaryIO

from .codex_app_server import STOCK_FRAME_BYTES


def policy(settings: dict) -> tuple:
    return tuple(
        settings.get(key)
        for key in (
            "approvalPolicy",
            "approvalsReviewer",
            "sandbox",
            "activePermissionProfile",
            "cwd",
            "runtimeWorkspaceRoots",
            "environments",
            "collaborationMode",
        )
    )


def _folders(changes: object) -> frozenset[str]:
    if not isinstance(changes, list) or not changes:
        return frozenset()
    folders = set()
    for change in changes:
        match change:
            case {"path": str(path), "kind": {"type": "add" | "delete" | "update"} as kind}:
                paths = [path]
                if kind.get("move_path") is not None:
                    paths.append(kind["move_path"])
                if kind.keys() - {"type", "move_path"}:
                    return frozenset()
            case _:
                return frozenset()
        for name in paths:
            if not isinstance(name, str) or not name or not name.isprintable():
                return frozenset()
            target = Path(name)
            try:
                if (
                    not target.name
                    or str(target.resolve()) != name
                    or not target.parent.is_dir()
                    or target.is_symlink()
                ):
                    return frozenset()
            except (OSError, RuntimeError, ValueError):
                return frozenset()
            folders.add(str(target.parent))
    return frozenset(folders)


def _reverse_rollout_lines(stream: BinaryIO) -> Iterator[bytes]:
    """Read complete records from a fixed end offset, newest first."""
    end = stream.seek(0, 2)
    if not end:
        return
    end -= 1
    stream.seek(end)
    if stream.read(1) != b"\n":
        raise ValueError("incomplete rollout append")
    parts: list[bytes] = []
    size = 0
    while end:
        start = max(0, end - 64 * 1024)
        stream.seek(start)
        block = stream.read(end - start)
        if len(block) != end - start:
            raise ValueError("rollout truncated while reading")
        end = start
        for index, part in enumerate(reversed(block.split(b"\n"))):
            if index:
                yield b"".join(reversed(parts))
                parts.clear()
                size = 0
            size += len(part)
            if size > STOCK_FRAME_BYTES:
                raise ValueError("rollout record exceeds the native frame limit")
            parts.append(part)
    if parts:
        yield b"".join(reversed(parts))


def command_access(settings: dict, params: dict) -> tuple[str, str]:
    """Read the signed provider's recorded call at this live request's turn and item.

    Codex omits sandbox_permissions from approval callbacks. Its canonical local
    history records the original arguments. The active turn must contain one
    open call and its matching task boundary. Never infer execution authority from prose.
    """
    path = settings["thread"].get("path")
    if not isinstance(path, str) or not Path(path).is_absolute():
        return "", ""
    access = ""
    permission = ""
    calls = 0
    try:
        with Path(path).open("rb") as stream:
            for line in _reverse_rollout_lines(stream):
                event = json.loads(line)
                body = event["payload"]
                if event["type"] == "turn_context":
                    profile = body.get("permission_profile")
                    if (
                        permission
                        or calls != 1
                        or body.get("turn_id") != params["turnId"]
                        or body.get("approval_policy") != "on-request"
                        or body.get("approvals_reviewer") not in (None, "user")
                        or body.get("cwd") != params["cwd"]
                        or not isinstance(profile, dict)
                        or profile.get("type") != "managed"
                        or not isinstance(profile.get("file_system"), dict)
                        or profile["file_system"].get("type") != "restricted"
                    ):
                        return "", ""
                    permission = json.dumps(profile, sort_keys=True, separators=(",", ":"))
                if event["type"] == "event_msg" and body.get("type") == "task_started":
                    if permission and calls == 1 and body.get("turn_id") == params["turnId"]:
                        return access, permission
                    return "", ""
                if event["type"] != "response_item" or body.get("call_id") != params["itemId"]:
                    continue
                calls += 1
                if (
                    body.get("type") != "function_call"
                    or body.get("name") != "exec_command"
                    or body.get("namespace")
                ):
                    return "", ""
                args = json.loads(body["arguments"])
                argv = shlex.split(params["command"])
                if len(argv) != 3 or argv[1] not in ("-c", "-lc") or argv[2] != args.get("cmd"):
                    return "", ""
                access = args.get("sandbox_permissions", "use_default")
                if access not in ("use_default", "require_escalated"):
                    return "", ""
                if args.get("additional_permissions") is not None:
                    return "", ""
    except (AttributeError, KeyError, OSError, TypeError, ValueError, RecursionError):
        pass
    return "", ""


@dataclass(frozen=True)
class Scope:
    category: str
    folders: frozenset[str]
    permission: str = ""

    @property
    def label(self) -> str:
        if self.category == "command":
            return "allow commands in this sandbox · this session (skid)"
        return "allow file edits in these folders · this session (skid)"

    @property
    def boundary(self) -> str:
        return "\n".join(sorted(self.folders))


@dataclass
class Selection:
    scope: Scope
    expected: object
    written: bool = False
    confirmed: bool = False


class Standing:
    """A policy change replaces this object, including its unconfirmed choices."""

    def __init__(self) -> None:
        self.granted: dict[str, Scope] = {}
        self.turn = ""
        self.requests: dict[str, int | str | None] = {}
        self.pending: dict[str, Selection] = {}

    def start_turn(self, turn: str) -> None:
        self.turn = turn
        self.requests.clear()
        self.pending.clear()

    def requested(self, params: dict, request_id: int | str) -> None:
        # A retry or subcommand can share its parent's item. Such a completion
        # cannot confirm a particular approval callback.
        item = params.get("itemId")
        if not isinstance(item, str) or not item:
            return
        self.requests[item] = request_id if item not in self.requests else None
        self.pending.pop(item, None)

    def scope(
        self,
        family: str,
        params: dict,
        request_id: int | str,
        settings: dict,
        changes: object,
    ) -> Scope | None:
        item = params.get("itemId")
        sandbox = settings.get("sandbox")
        if (
            params.get("turnId") != self.turn
            or not self.turn
            or not isinstance(item, str) or not item
            or self.requests.get(item) != request_id
            or settings.get("approvalsReviewer") != "user"
            or not isinstance(sandbox, dict)
            or sandbox.get("type") not in ("workspaceWrite", "readOnly")
        ):
            return None
        envs = settings.get("environments")
        if (
            not isinstance(envs, list)
            or len(envs) != 1
            or not isinstance(envs[0], dict)
            or envs[0].get("environmentId") != "local"
        ):
            return None
        if family == "file":
            folders = _folders(changes)
            root = params.get("grantRoot")
            if folders and (root is None or isinstance(root, str) and root in folders):
                return Scope(family, folders)
        if (
            family == "command"
            and settings.get("approvalPolicy") == "on-request"
            and params.get("environmentId") == "local"
            and params.get("approvalId") is None
            and params.get("networkApprovalContext") is None
            and params.get("additionalPermissions") is None
            and params.get("cwd") == settings.get("cwd")
            and isinstance(params.get("cwd"), str)
            and isinstance(params.get("availableDecisions"), list)
            and "accept" in params["availableDecisions"]
        ):
            access, permission = command_access(settings, params)
            if access == "use_default":
                return Scope(family, frozenset({params["cwd"]}), permission)
        return None

    def covers(self, scope: Scope) -> bool:
        grant = self.granted.get(scope.category)
        return (
            grant is not None
            and grant.permission == scope.permission
            and scope.folders <= grant.folders
        )

    def select(self, params: dict, scope: Scope, changes: object) -> Selection:
        expected = params["command"] if scope.category == "command" else changes
        selected = Selection(scope, expected)
        self.pending[params["itemId"]] = selected
        return selected

    def completed(self, item: dict[str, Any]) -> None:
        if item["id"] in self.requests:
            self.requests[item["id"]] = None
        pending = self.pending.pop(item["id"], None)
        if not pending or item.get("status") != "completed":
            return
        scope, expected = pending.scope, pending.expected
        if scope.category == "file":
            if item.get("type") != "fileChange" or item.get("changes") != expected:
                return
        elif (
            item.get("type") != "commandExecution" or item.get("cwd") not in scope.folders
            or item.get("command") != expected
        ):
            return
        pending.confirmed = True
        self.retain(pending)

    def retain(self, selection: Selection) -> None:
        # The matching native effect can arrive while the response is draining.
        if not selection.written or not selection.confirmed:
            return
        scope = selection.scope
        previous = self.granted.get(scope.category)
        if previous and scope.category == "file":
            scope = Scope("file", previous.folders | scope.folders)
        self.granted[scope.category] = scope
