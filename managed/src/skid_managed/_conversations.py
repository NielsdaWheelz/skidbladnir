"""Skid conversation identities, saved lineage and read-only thread references."""

from __future__ import annotations

import json
import os
import shlex
import sys
import time
from pathlib import Path
from typing import Any
from uuid import UUID

from ._worker_review import replace_file


def _uuid(value: object) -> bool:
    try:
        return isinstance(value, str) and str(UUID(value)) == value
    except ValueError:
        return False


def _records(results: Path, environment: str) -> list[dict[str, Any]]:
    records = []
    for path in sorted(results.glob("managed-*.identity.json")):
        row = json.loads(path.read_bytes())
        if row["environment"] == environment:
            records.append(row)
    return records


def find_conversation(
    results: Path,
    environment: str,
    thread: str,
    *,
    provider: str,
    account: str,
    cwd: str | None = None,
    by_native: bool = False,
) -> dict[str, Any] | None:
    key = "native" if by_native else "thread"
    matches = [row for row in _records(results, environment) if row[key] == thread]
    matches = [
        row for row in matches if row["provider"] == provider.lower() and row["account"] == account
    ]
    if not matches:
        return None
    keys = {(row["native"], row["thread"], row["cwd"]) for row in matches}
    if len(keys) != 1 or cwd and matches[0]["cwd"] != cwd:
        raise ValueError("saved conversation scope changed")
    return max(matches, key=lambda row: row["updated"])


class ConversationBinding:
    def __init__(
        self,
        results: Path,
        socket_name: str,
        environment: str,
        provider: str,
        account: str,
        profile: str,
        cwd: str,
        launch_id: str,
    ) -> None:
        if (
            not socket_name
            or Path(socket_name).name != socket_name
            or not environment
            or not _uuid(launch_id)
        ):
            raise ValueError("incomplete conversation birth")
        self.results, self.environment = results, environment
        self.path = results / f"managed-{socket_name}.identity.json"
        self.scope = dict(
            environment=environment,
            provider=provider.lower(),
            account=account,
            profile=profile,
            cwd=str(Path(cwd).resolve()),
        )
        self.launch_id = launch_id
        self.row: dict[str, Any] = {}
        self.expected: str | None = None
        self.public = launch_id
        self.parent = os.environ.get("SKID_FORK_PARENT", "")
        self.through = os.environ.get("SKID_FORK_TURN", "")
        self.side = os.environ.get("SKID_FORK_MODE") == "side"
        self.fork_native = os.environ.get("SKID_FORK_NATIVE", "")
        if (
            self.parent
            and not _uuid(self.parent)
            or self.fork_native
            and not _uuid(self.fork_native)
        ):
            raise ValueError("invalid saved fork identity")

    def resolve(self, resume: str | None) -> str | None:
        if self.path.exists():
            self.row = json.loads(self.path.read_bytes())
            if any(self.row.get(k) != v for k, v in self.scope.items()):
                raise ValueError("saved conversation scope changed")
            self.public, self.expected = self.row["thread"], self.row["native"]
            if resume and resume not in (self.public, self.expected):
                raise ValueError("resume conflicts with saved conversation")
        elif self.fork_native:
            if not self.parent or resume and resume != self.fork_native:
                raise ValueError("fork binding conflicts with resume")
            self.expected = self.fork_native
        elif resume:
            if not _uuid(resume):
                raise ValueError("invalid saved conversation id")
            row = find_conversation(
                self.results,
                self.environment,
                resume,
                provider=self.scope["provider"],
                account=self.scope["account"],
                cwd=self.scope["cwd"],
            )
            if row is None:
                row = find_conversation(
                    self.results,
                    self.environment,
                    resume,
                    by_native=True,
                    provider=self.scope["provider"],
                    account=self.scope["account"],
                    cwd=self.scope["cwd"],
                )
            if row:
                self.row = row
                self.public, self.expected = row["thread"], row["native"]
            else:
                self.public = self.expected = resume
        return self.expected

    def bind(self, native_thread: str) -> str:
        if not _uuid(native_thread) or self.expected and self.expected != native_thread:
            raise ValueError("provider opened a different conversation")
        if not self.row:
            self.row = {
                **self.scope,
                "thread": self.public,
                "native": native_thread,
                "parent": self.parent,
                "through": self.through,
                "side": self.side,
                "title": "side chat" if self.side else "new conversation",
                "updated": time.time(),
                "userAt": None,
            }
        self._save()
        self.expected = native_thread
        return self.public

    def _save(self) -> None:
        replace_file(
            self.path, json.dumps(self.row, ensure_ascii=False, separators=(",", ":")).encode()
        )

    def note_user(self, text: str) -> None:
        if not self.row:
            raise ValueError("conversation was never opened")
        title = " ".join(text.split())[:96].strip()
        if self.row["userAt"] is None and title:
            self.row["title"] = title
        self.row["updated"] = self.row["userAt"] = time.time()
        self._save()

    def catalog(self, query: str) -> list[dict[str, str]]:
        value = catalog(
            self.results,
            self.environment,
            {
                "sourceEnvironment": self.environment,
                "sourceThread": self.public,
                "environment": self.environment,
                "query": query,
            },
        )
        return value["threads"]

    def resolve_references(
        self, brief: str, selected: list[dict], verified: list[dict], action: str
    ) -> str:
        if not selected:
            return brief
        if not _uuid(action) or len(selected) > 64 or selected != verified:
            raise ValueError("thread reference unavailable")
        seen: set[str] = set()
        attachments = []
        for ref in selected:
            context = ref["contextId"]
            token = f"](skid-context://v1/thread/{context})"
            if (
                not _uuid(context)
                or context in seen
                or token not in brief
                or not _uuid(ref["threadId"])
            ):
                raise ValueError("thread reference unavailable")
            if (ref["environmentId"], ref["threadId"]) == (self.environment, self.public):
                raise ValueError("cannot reference the receiving thread")
            seen.add(context)
            command = shlex.join(
                [
                    "skid",
                    "reference-read",
                    "--machine-id",
                    self.environment,
                    "--id",
                    action,
                    "--context-id",
                    context,
                    "--json",
                ]
            )
            attachments.append(
                {
                    "contextId": context,
                    "environmentId": ref["environmentId"],
                    "threadId": ref["threadId"],
                    "title": ref["title"],
                    "read": command,
                }
            )
        return (
            brief
            + "\n\nAttached conversation references (read only, on demand)\n"
            + json.dumps(attachments, ensure_ascii=False, separators=(",", ":"))
        )


def catalog(results: Path, environment: str, query: dict[str, Any]) -> dict[str, Any]:
    from ._conversation_search import matches

    if query["environment"] != environment:
        raise ValueError("different reference host")
    if "current" in query:
        thread = query["current"]
        if not _uuid(thread):
            raise ValueError("invalid conversation")
        rows = [row for row in _records(results, environment) if row["thread"] == thread]
        if not rows:
            raise ValueError("unknown app conversation")
        keys = ("provider", "profile", "account", "cwd", "thread", "native")
        if len({tuple(row[k] for k in keys) for row in rows}) != 1:
            raise ValueError("ambiguous current conversation")
        return {k: rows[0][k] for k in keys}
    if "resolve" in query:
        target = query["resolve"]
        thread = target["thread"]
        if not _uuid(thread):
            raise ValueError("invalid conversation")
        args = dict(
            provider=target["provider"], account=target["account"], cwd=target.get("cwd") or None
        )
        app = find_conversation(results, environment, thread, **args)
        native = find_conversation(results, environment, thread, by_native=True, **args)
        if app and native and app["thread"] != native["thread"]:
            raise ValueError("ambiguous conversation identifier")
        bound = app or native
        return {
            "app": bound["thread"] if bound else thread,
            "native": bound["native"] if bound else thread,
        }
    source = query["sourceThread"] if query["sourceEnvironment"] == environment else ""
    selected = set(query.get("threadIds", []))
    if len(selected) > 64 or any(not _uuid(value) for value in selected):
        raise ValueError("invalid selected conversation")
    latest: dict[str, dict] = {}
    for row in _records(results, environment):
        thread = row["thread"]
        if thread == source or selected and thread not in selected:
            continue
        previous = latest.get(thread)
        if previous is not None and any(
            previous[key] != row[key] for key in ("native", "account", "provider", "cwd")
        ):
            raise ValueError("ambiguous saved conversation")
        if previous is None or row["updated"] > previous["updated"]:
            latest[thread] = row
    allowed = [
        row
        for row in latest.values()
        if not row.get("archived")
        and (not row["side"] or source and row["parent"] == source and row["userAt"] is not None)
    ]
    if query.get("inventory"):
        return {
            "environmentId": environment,
            "bindings": {
                row["thread"]: {key: row[key] for key in ("native", "cwd", "account", "profile")}
                for row in allowed
            },
        }
    if "eligible" in query:
        eligible = set(query["eligible"])
        allowed = [row for row in allowed if row["thread"] in eligible]
    refs = {
        row["thread"]: {
            "environmentId": environment,
            "threadId": row["thread"],
            "title": row["title"],
        }
        for row in allowed
    }
    out: dict[str, Any] = {"environmentId": environment, "threads": []}
    if selected:
        out["threads"] = list(refs.values())
        # Consumed by the local host for a second native-visibility check. Never
        # forwarded to a peer or caller.
        out["bindings"] = {
            row["thread"]: {key: row[key] for key in ("native", "cwd", "account", "profile")}
            for row in allowed
        }
    else:
        exact, loose, strong = matches(
            query.get("query", ""), allowed, query.get("now", 0) / 1000 or time.time()
        )
        # Five rows from each pass suffice for the fleet's final five.
        out["hasStrong"] = strong
        ids = dict.fromkeys([*exact, *loose])
        out["matches"] = [
            {"ref": refs[thread], "exact": exact.get(thread), "loose": loose.get(thread)}
            for thread in ids
        ]
        out["threads"] = [refs[thread] for thread in (exact if strong else loose)]
    return out


def catalog_main(arguments: list[str]) -> None:
    if len(arguments) != 2:
        raise SystemExit("expected a results directory and environment")
    try:
        query = json.loads(sys.stdin.buffer.read(65537))
        value = catalog(Path(arguments[0]), arguments[1], query)
        print(json.dumps(value, ensure_ascii=False, separators=(",", ":")))
    except (KeyError, TypeError, ValueError, OSError):
        raise SystemExit("conversation catalog unavailable") from None
