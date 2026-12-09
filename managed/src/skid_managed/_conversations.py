"""Skid conversation identities, saved lineage and read-only thread references."""

from __future__ import annotations

import json
import os
import shlex
import sqlite3
import subprocess
import sys
import time
from contextlib import closing
from pathlib import Path
from typing import Any
from uuid import UUID

from ._app_history import AppHistory, _path, open_history
from ._worker_review import replace_file


def _uuid(value: object) -> bool:
    try:
        return isinstance(value, str) and str(UUID(value)) == value
    except ValueError:
        return False


def _records(
    results: Path,
    environment: str,
    retired_visits: set[tuple[str, str, str]] | None = None,
    *,
    threads: set[str] | None = None,
    include_sides: bool = False,
    maintenance: bool = False,
) -> list[dict[str, Any]]:
    records = []
    contexts = {}
    deleted: set[str] = set()
    titles: dict[str,str] = {}
    sides: dict[str, list[tuple[Path, dict[str, Any]]]] = {}
    for path in sorted(
        (*results.glob("managed-*.identity.json"), *results.glob("saved-*.identity.json"))
    ):
        try:
            row = json.loads(path.read_bytes())
            if maintenance and (not isinstance(row, dict) or not {"environment", "thread", "provider", "native", "account", "side", "updated"} <= row.keys()):
                continue
        except (ValueError, OSError):
            if maintenance:
                continue
            raise
        if row["environment"] != environment:
            continue
        thread = row["thread"]
        if threads is not None and thread not in threads and not (
            include_sides and row["side"] and row["parent"] in threads
        ):
            continue
        # A parent's one commit hides its exact attached side chats at the same instant.
        if row["side"] and row["parent"] not in contexts:
            contexts[row["parent"]] = AppHistory.context_visits(results, row["parent"], deleted=deleted, titles=titles)
        if thread not in contexts:
            contexts[thread] = AppHistory.context_visits(results, thread, deleted=deleted, titles=titles)
        replacements, retired = contexts[thread]
        if retired_visits is not None:
            retired_visits.update(retired)
        native = row["native"]
        row["native"] = replacements.get(native, native)
        if (row["provider"], row["account"], row["native"]) in retired:
            continue
        if thread in titles:
            row["title"] = titles[thread]
        records.append(row)
        if row["side"]:
            sides.setdefault(row["thread"], []).append((path, row))
    for thread, generations in sides.items():
        if any(row["userAt"] is not None for _, row in generations):
            continue
        # An old pane may have closed before the app changed provider.
        path, current = max(generations, key=lambda entry: entry[1]["updated"])
        if len(generations) > 1 and (transfer := handoff(results, environment, thread)):
            if transfer["phase"] not in ("committed", "failed", "blocked"):
                continue
            active = transfer["destination" if transfer["phase"] == "committed" else "source"]
            if current["native"] != active["native"] or current["account"] != active["account"]:
                continue
        marker = path.with_name(path.name.removesuffix(".identity.json") + ".closed")
        try:
            if not marker.exists() or marker.read_text() != thread:
                continue
            for source, _ in generations:
                journal = json.loads(source.with_suffix("").with_suffix(".json").read_bytes())
                if any(
                    entry.get("input_mode") and entry["state"] not in ("refused", "invalid")
                    for entry in journal["entries"].values()
                ):
                    break
            else:
                if not AppHistory.has_local_work(results, thread):
                    for _, row in generations:
                        row["closedReason"] = "unused"
        except (OSError, ValueError, KeyError, sqlite3.Error):
            # Missing evidence keeps this one side chat available.
            continue
    for row in records:
        if row["thread"] in deleted:
            row["closedReason"] = "deleted"
    return records


def handoff(results: Path, environment: str, thread: str) -> dict[str, Any] | None:
    if not _uuid(thread):
        raise ValueError("invalid handoff app thread")
    try:
        ident = (results / f"conversation-{thread}.handoff").read_text().strip()
    except FileNotFoundError:
        return None
    if not _uuid(ident):
        raise ValueError("invalid saved handoff id")
    row = json.loads((results / f"handoff-{ident}.json").read_bytes())
    if (
        row["id"] != ident
        or row["environment"] != environment
        or row["source"]["thread"] != thread
        or row["destination"]["thread"] != thread
    ):
        raise ValueError("handoff belongs to a different app conversation")
    return row


def find_conversation(
    results: Path,
    environment: str,
    thread: str,
    *,
    provider: str,
    account: str,
    cwd: str | None = None,
    by_native: bool = False,
    include_closed: bool = False,
    snapshot: tuple[list[dict[str, Any]], set[tuple[str, str, str]]] | None = None,
) -> dict[str, Any] | None:
    key = "native" if by_native else "thread"
    retired: set[tuple[str, str, str]] = set()
    if snapshot is None:
        # A retired native id can belong to any app in this environment.
        records = _records(results, environment, retired, threads=None if by_native else {thread})
    else:
        records, retired = snapshot
    matches = [row for row in records if row[key] == thread]
    matches = [
        row for row in matches if row["provider"] == provider.lower() and row["account"] == account
    ]
    if matches:
        apps = {row["thread"] for row in matches}
        if len(apps) != 1:
            raise ValueError("ambiguous app conversation")
        transition = handoff(results, environment, next(iter(apps)))
        if transition:
            active = transition["destination" if transition["phase"] == "committed" else "source"]
            current = [row for row in matches if row["cwd"] == active["cwd"]]
            if not current or cwd and cwd != active["cwd"]:
                raise ValueError("this conversation moved to another workspace")
            matches = current
    if not matches:
        if by_native and (provider.lower(), account, thread) in retired:
            raise ValueError("this native conversation predates a clear")
        return None
    if not include_closed and (reason := matches[0].get("closedReason")):
        raise ValueError("this app conversation was deleted" if reason == "deleted" else "this unused side chat was closed")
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
        self._checkout_entry = None
        self.launch_id = launch_id
        self.row: dict[str, Any] = {}
        self.history: AppHistory | None = None
        self.expected: str | None = None
        self.recovery_id = ""
        self.worktree_source: Path | None = None
        self.worktree_recovery: Path | None = None
        self.public = launch_id
        self.switch = os.environ.get("SKID_SWITCH_APP", "")
        self.inherited: dict[str, Any] = {}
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

    def resolve(self, resume: str | None, *, restore_app: bool = False) -> str | None:
        from . import _prompt_checkpoint

        owner = None
        self._checkout_entry = _prompt_checkpoint.entering(self.results, self.scope["cwd"])
        if self.switch and not self.path.exists():
            transition = handoff(self.results, self.environment, self.switch)
            if (
                transition is None
                or transition["id"] != self.launch_id
                or transition["phase"] != "starting"
            ):
                raise ValueError("provider handoff is no longer pending")
            end = transition["destination"]
            if (end["provider"].lower(), end["profile"], end["account"], end["cwd"]) != (
                self.scope["provider"],
                self.scope["profile"],
                self.scope["account"],
                self.scope["cwd"],
            ) or (end.get("native") or None) != resume:
                raise ValueError("different receiving provider session")
            start = transition["source"]
            prior = find_conversation(
                self.results,
                self.environment,
                self.switch,
                provider=start["provider"],
                account=start["account"],
                cwd=start["cwd"],
            )
            if not prior or prior["native"] != start["native"]:
                raise ValueError("previous native conversation changed")
            if transition.get("request", {}).get("worktree"):
                self.worktree_source = Path(start["cwd"])
            owner = prior
            self.inherited = {
                k: prior[k] for k in ("title", "updated", "userAt", "parent", "through", "side")
            }
            if self.scope["cwd"] == prior["cwd"]:
                self.inherited["settlementBranch"] = prior.get("settlementBranch")
            if "created" in prior:
                self.inherited["created"] = prior["created"]
            self.public, self.expected = self.switch, resume
        elif self.path.exists():
            self.row = json.loads(self.path.read_bytes())
            replacements, retired = AppHistory.context_visits(self.results, self.row["thread"])
            self.row["native"] = replacements.get(self.row["native"], self.row["native"])
            if (self.row["provider"], self.row["account"], self.row["native"]) in retired:
                raise ValueError("this provider visit predates a clear")
            if resume:
                resume = replacements.get(resume, resume)
            if self.row["side"] and self.row["userAt"] is None:
                find_conversation(
                    self.results,
                    self.environment,
                    self.row["thread"],
                    provider=self.scope["provider"],
                    account=self.scope["account"],
                )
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
                transfer = handoff(self.results, self.environment, self.public)
                if transfer and transfer["phase"] == "failed":
                    prior = transfer["source"]
                    replacements, _ = AppHistory.context_visits(self.results, self.public)
                    if (
                        replacements.get(prior["native"], prior["native"]) != self.expected
                        or any(
                            self.scope[key] != prior[key] for key in ("account", "profile", "cwd")
                        )
                        or self.scope["provider"] != prior["provider"].lower()
                    ):
                        raise ValueError("the failed handoff can only resume its confirmed source")
                    self.recovery_id = transfer["id"]
                    if transfer.get("request", {}).get("worktree"):
                        self.worktree_recovery = Path(transfer["destination"]["cwd"])
            else:
                self.public = self.expected = resume
        from . import _app_lifecycle

        # Covers recovery, raw native-id resume and returning provider visits before opening a writer.
        owner = self.row or owner
        if (
            owner
            and ((state := _app_lifecycle.read(self.results, owner)["state"]) == "deleted"
                 or (state == "archived") != restore_app)
        ):
            raise ValueError("saved archive selection changed")
        if restore_app and not owner:
            raise ValueError("no app archive for this native selection")
        return self.expected

    def bind(self, native_thread: str, *, replace_empty: bool = False) -> str:
        fresh_ledger = not (self.row or self.expected or self.switch or self.parent or self.fork_native or self.side)
        if replace_empty:
            if not self.row or self.expected != self.row["native"]:
                raise ValueError("unconfirmed turnless conversation")
            previous = AppHistory(self.results, self.row)
            try:
                previous.replace_empty(native_thread)
            finally:
                previous.db.close()
            self.row["native"] = self.expected = native_thread
            if previous.ledger_candidate:
                self.row["ledgerBirth"] = AppHistory.ledger_birth(self.scope["provider"], native_thread)
                fresh_ledger = True
        if not _uuid(native_thread) or self.expected and self.expected != native_thread:
            raise ValueError("provider opened a different conversation")
        if not self.row:
            from ._worktree_layout import optional_git

            automatic_title = os.environ.get("SKID_AUTOMATIC_TITLE") == "true"
            try:
                branch = optional_git(Path(self.scope["cwd"]), "symbolic-ref", "--short", "HEAD") or ""
            except (OSError, subprocess.TimeoutExpired):
                branch = None
            self.row = {
                "settlementBranch": branch,
                **self.scope,
                "thread": self.public,
                "native": native_thread,
                "parent": self.parent,
                "through": self.through,
                "side": self.side,
                "title": self.scope["profile"] if automatic_title else "side chat" if self.side else "new conversation",
                "created": time.time(),
                "updated": time.time(),
                "userAt": None,
                **({"initialTitle": None} if automatic_title else {}),
                **self.inherited,
            }
            if fresh_ledger:
                self.row["ledgerBirth"] = AppHistory.ledger_birth(self.scope["provider"], native_thread)
        self.history = AppHistory(self.results, self.row)
        self.history.ledger_ready = fresh_ledger
        if self.parent and self.through and not self.switch:
            parent = find_conversation(
                self.results,
                self.environment,
                self.parent,
                provider=self.scope["provider"],
                account=self.scope["account"],
            )
            if parent is None:
                raise ValueError("selected fork source is no longer available")
            self.history.inherit(self.results, parent, self.through)
        self.history.sync_question_files()
        if self.recovery_id:
            transfer = handoff(self.results, self.environment, self.public)
            if not transfer or transfer["id"] != self.recovery_id or transfer["phase"] != "failed":
                raise ValueError("provider handoff changed during recovery")
            self.row["recoveredHandoff"] = self.recovery_id
        self._save()
        self.expected = native_thread
        if self._checkout_entry is not None:
            self._checkout_entry.close()
            self._checkout_entry = None
        return self.public

    def start_fresh(self, action: str, native: str, settings: dict[str, str]) -> None:
        if self.history is None:
            raise ValueError("no app history for the active visit")
        self.history.start_fresh(action, native, settings)
        self.row["native"] = self.expected = native
        self._save()

    def _save(self) -> None:
        replace_file(
            self.path, json.dumps(self.row, ensure_ascii=False, separators=(",", ":")).encode()
        )

    def note_user(self, text: str, *, authored: bool = True) -> bool:
        if not self.row:
            raise ValueError("conversation was never opened")
        title = " ".join(text.split())[:96].strip()
        generate = (
            authored
            and self.row.get("initialTitle", "") is None
            and os.environ.get("SKID_AUTOMATIC_TITLE") == "true"
        )
        if generate:
            self.row["initialTitle"] = ""  # Claim once with the admission, including across restarts.
        if self.row["userAt"] is None and title and "initialTitle" not in self.row:
            self.row["title"] = title
        self.row["updated"] = self.row["userAt"] = time.time()
        self._save()
        return generate

    def save_initial_title(self, title: str) -> None:
        self.row["initialTitle"] = self.row["title"] = title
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
        if not isinstance(value, dict):
            raise ValueError("expected a thread reference catalog")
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


_VISIT_KEYS = ("provider", "profile", "account", "cwd", "thread", "native")


def _current_row(
    results: Path, environment: str, thread: str, rows: list[dict], read_only: bool
) -> dict:
    if not rows or any(row.get("closedReason") for row in rows):
        raise ValueError("unknown app conversation")
    transition = handoff(results, environment, thread)
    if transition:
        state = transition["phase"]
        if not read_only:
            if state in ("closing", "released", "starting"):
                return {"transition": transition["id"]}
            if state == "failed" and not any(
                row.get("recoveredHandoff") == transition["id"] for row in rows
            ):
                raise ValueError("provider handoff needs explicit resume")
        target = dict(transition["destination" if state == "committed" else "source"])
        replacements, _ = AppHistory.context_visits(results, thread)
        if native := target.get("native"):
            target["native"] = replacements.get(native, native)
        rows = [
            row
            for row in rows
            if all(
                row[k] == (target[k].lower() if k == "provider" else target[k]) for k in _VISIT_KEYS
            )
        ]
    if not rows or len({tuple(row[k] for k in _VISIT_KEYS) for row in rows}) != 1:
        raise ValueError("ambiguous current conversation")
    return max(rows, key=lambda r: r["updated"])


def _maintenance_candidates(results: Path, environment: str, after: str, *, recovery: bool) -> dict:
    from . import _app_lifecycle, _usage_recovery
    from ._worktrees import attached_record

    threads = sorted(
        t
        for path in results.glob("conversation-*.sqlite3")
        if _uuid(t := path.stem.removeprefix("conversation-")) and t > after
    )
    visits: dict[str, list[dict]] = {}
    for thread in threads[:64]:
        try:
            with closing(open_history(_path(results, thread))) as db:
                if db.execute("SELECT environment,thread FROM app").fetchall() != [
                    (environment, thread)
                ]:
                    continue
                if recovery:
                    failure = _app_lifecycle._state(db).get("usageLimit")
                    if not isinstance(failure, dict) or failure.get("recoveryState") != "armed":
                        continue
                visits[thread] = []
        except (OSError, ValueError, KeyError, TypeError, sqlite3.Error):
            continue  # One unreadable history cannot prevent maintenance on the others.
    if visits:
        for row in _records(results, environment, threads=set(visits), maintenance=True):
            visits[row["thread"]].append(row)
    candidates = []
    now = _app_lifecycle._now()
    for thread, rows in visits.items():
        try:
            row = _current_row(results, environment, thread, rows, False)
            if "transition" in row:
                continue
            with closing(open_history(_path(results, thread))) as db:
                if recovery:
                    if due := _usage_recovery.due(db, row):
                        candidates.append({key: row[key] for key in _VISIT_KEYS} | due)
                    continue
                snap = _app_lifecycle.settlement_snapshot(db, row, _app_lifecycle._state(db), now)
            if not snap:
                continue
            record = attached_record(results, thread, row["cwd"])
            project = json.loads(record.read_bytes())["project"] if record else row["cwd"]
            candidates.append(
                dict(
                    thread=thread,
                    cwd=row["cwd"],
                    project=project,
                    profile=row["profile"],
                    account=row["account"],
                    branch=row.get("settlementBranch"),
                    snapshot=snap,
                )
            )
        except (OSError, ValueError, KeyError, TypeError, sqlite3.Error):
            continue
    return {"candidates": candidates, "next": threads[63] if len(threads) > 64 else ""}


def catalog(results: Path, environment: str, query: dict[str, Any]) -> dict[str, Any] | list[str]:
    from . import _app_lifecycle
    from ._conversation_search import matches

    if query["environment"] != environment:
        raise ValueError("different reference host")
    if "settlementCandidates" in query:
        return _maintenance_candidates(results, environment, query["settlementCandidates"], recovery=False)
    if "usageRecoveryDue" in query:
        return _maintenance_candidates(results, environment, query["usageRecoveryDue"], recovery=True)
    if "adopt" in query:
        native = query["adopt"]
        address = native["conversation"]
        thread = address["thread"]
        if not _uuid(thread) or any(
            r["thread"] == thread or (r["native"] == thread and r["account"] == address["account"])
            for r in _records(results, environment)
        ):
            raise ValueError("saved conversation changed before adoption")
        from datetime import datetime

        row = dict(
            environment=environment,
            thread=thread,
            native=thread,
            provider=address["provider"].lower(),
            account=address["account"],
            profile=query["profile"],
            cwd=native["cwd"],
            title=native.get("name", ""),
            created=datetime.fromisoformat(native["createdAt"]).timestamp() if native.get("createdAt") else 0,
            updated=datetime.fromisoformat(native["updatedAt"]).timestamp(),
            parent="",
            through="",
            side=False,
            userAt=None,
        )
        results.mkdir(mode=0o700, parents=True, exist_ok=True)
        history = AppHistory(results, row)
        history.db.close()
        replace_file(results / f"saved-{thread}.identity.json", json.dumps(row).encode())
        return row
    if "pullWatch" in query:
        from ._pull_watch import update, watches

        command = query["pullWatch"]
        if command["operation"] == "list":
            return watches(results, environment, command.get("after", ""))
        owners = _records(results, environment, threads={command["thread"]})
        if not owners or any(row.get("closedReason") for row in owners):
            raise ValueError("unknown pull request watch owner")
        return update(results, max(owners, key=lambda row: row["updated"]), command)
    if "mcpApp" in query:
        from . import _mcp_apps
        target = query["mcpApp"]
        thread = target["thread"]
        rows = _records(results, environment, threads={thread})
        if not rows or any(row.get("closedReason") for row in rows):
            return {"state": "missing"}
        return _mcp_apps.saved(results, environment, thread, target["id"], target["request"])
    if "pullRequests" in query:
        from ._thread_pulls import thread_pulls

        target = query["pullRequests"]
        rows = _records(results, environment, threads={target["thread"]})
        if not rows or any(row.get("closedReason") for row in rows):
            raise ValueError("unknown app conversation")
        return thread_pulls(results, max(rows, key=lambda row: row["updated"]), target)
    if "linkIssue" in query:
        target = query["linkIssue"]
        rows = _records(results, environment, threads={target["thread"]})
        if not rows or any(r.get("closedReason") for r in rows):
            raise ValueError("unknown app conversation")
        history = AppHistory(results, max(rows, key=lambda r: r["updated"]))
        try:
            return {"issue": history.link_issue(target["issue"])}
        finally:
            history.db.close()
    if "lifecycle" in query:
        target = query["lifecycle"]
        sides = bool(target.get("sideChats"))
        rows = _records(results, environment, threads={target["thread"]}, include_sides=sides)
        if "archivedDraft" in target:
            from ._archived_draft import archived_draft, visit

            request, selected = target["archivedDraft"], target.get("owner", {})
            matched = [r for r in rows if r.get("provider") == selected.get("provider", "").lower()
                       and all(r[k] == selected.get(k) for k in ("native", "account", "profile", "cwd"))]
            if not matched or any(r.get("closedReason") for r in rows):
                return {"state": "conflict" if request else "missing"}
            row = max(matched, key=lambda r: r["updated"])
            return archived_draft(results, row, all(visit(r) == visit(row) for r in rows), request)
        if sides:
            return sorted(
                {
                    r["thread"]
                    for r in rows
                    if r["side"] and r["parent"] == target["thread"] and not r.get("closedReason")
                }
            )
        if not rows and target.get("id") and "command" not in target:
            return {"state": "missing"}
        if not rows or any(r.get("closedReason") for r in rows) and not (
            "cancelled" in target or target.get("id") and "command" not in target
        ):
            raise ValueError("unknown app conversation")
        if owner := target.get("owner"):
            selected = next(
                (
                    r
                    for r in rows
                    if r["provider"] == owner["provider"].lower()
                    and all(r[k] == owner[k] for k in ("native", "account", "cwd"))
                ),
                None,
            )
            if selected is None:
                raise ValueError("the selected provider visit changed")
            row = selected
        else:
            row = max(rows, key=lambda x: x["updated"])
        if "titleHost" in target:
            from . import _thread_title

            return _thread_title.request(results, row, target)
        if "cancelled" in target:
            return _app_lifecycle.read(
                results, row, cancelled=(target["ledger"], target["cancelled"])
            )
        if "command" not in target:
            return _app_lifecycle.read(results, row, target.get("id", ""), target.get("match"))
        if not owner:
            raise ValueError("a lifecycle change needs the selected provider visit")
        history = AppHistory(results, row)
        try:
            if target.get("requireEmpty") and (
                row.get("userAt") is not None
                or history.db.execute(
                    "SELECT EXISTS(SELECT 1 FROM messages) OR EXISTS(SELECT 1 FROM authored)"
                ).fetchone()[0]
            ):
                raise ValueError("the retained provider conversation is unavailable")
            return _app_lifecycle.change(
                history.db,
                row,
                target["id"],
                target["command"],
                blocked=target.get("blocked", ""),
                dormant=_app_lifecycle.dormant_ledgers(results, row),
                auto=target.get("auto"),
                sides=target.get("archiveSides") or [],
            )
        finally:
            history.db.close()
    if "orchestrationRead" in query:
        from ._orchestration_history import read

        request = query["orchestrationRead"]
        thread = request["conversation"]["conversation"]["thread"]
        rows = _records(results, environment, threads={thread})
        if not rows or any(row.get("closedReason") for row in rows):
            return {"kind": "gap", "reason": "saved_conversation_unavailable"}
        binding = _current_row(results, environment, thread, rows, True)
        return read(results, binding, request)
    if "history" in query:
        from ._app_history import reference_page

        request = query["history"]
        rows = _records(results, environment, threads={request["thread"]})
        if not rows or any(row.get("closedReason") for row in rows):
            raise ValueError("unknown app conversation")
        row = max(rows, key=lambda r: r["updated"])
        return {
            **reference_page(
                results, row, request.get("after", ""), request.get("item", ""), with_activity=True,
                link_index=request.get("linkIndex")
            ),
            "thread": {
                "environmentId": environment,
                "threadId": row["thread"],
                "title": row["title"],
            },
        }
    if "current" in query:
        thread = query["current"]
        if not _uuid(thread):
            raise ValueError("invalid conversation")
        rows = _records(results, environment, threads={thread})
        if not rows:
            return {"missing": thread}
        if any(row.get("closedReason") == "deleted" for row in rows):
            return {"deleted": thread}
        row = _current_row(results, environment, thread, rows, query.get("readOnly", False))
        return row if "transition" in row else {k: row[k] for k in _VISIT_KEYS}
    if "visit" in query:
        target = query["visit"]
        visits = {
            row["native"]
            for row in _records(results, environment, threads={target["thread"]})
            if row["provider"] == target["provider"].lower()
            and row["account"] == target["account"]
            and row["cwd"] == target["cwd"]
        }
        if len(visits) > 1:
            raise ValueError("ambiguous native visit in this workspace")
        return {"native": next(iter(visits), "")}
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
        if (
            bound
            and query.get("requireOpen")
            and _app_lifecycle.read(results, bound)["state"] == "archived"
        ):
            raise ValueError("restore the archived conversation first")
        return {
            "app": bound["thread"] if bound else thread,
            "native": bound["native"] if bound else thread,
        }
    source = query["sourceThread"] if query["sourceEnvironment"] == environment else ""
    selected = set(query.get("threadIds", []))
    if len(selected) > 64 or any(not _uuid(value) for value in selected):
        raise ValueError("invalid selected conversation")
    latest: dict[str, dict] = {}
    for row in _records(results, environment, threads=selected or None):
        thread = row["thread"]
        if thread == source:
            continue
        transfer = handoff(results, environment, thread)
        if transfer:
            desired = dict(
                transfer["destination" if transfer["phase"] == "committed" else "source"]
            )
            replacements, _ = AppHistory.context_visits(results, thread)
            if native := desired.get("native"):
                desired["native"] = replacements.get(native, native)
            if row["provider"] != desired["provider"].lower() or any(
                row[k] != desired[k] for k in ("account", "native", "profile", "cwd")
            ):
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
        and not row.get("closedReason")
        and (not row["side"] or source and row["parent"] == source and row["userAt"] is not None)
        and _app_lifecycle.read(results, row)["state"] != "archived"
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
