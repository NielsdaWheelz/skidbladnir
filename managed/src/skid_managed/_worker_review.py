"""Private receipts and pending entries owned by one managed worker."""

from __future__ import annotations

import hashlib
import json
import os
import re
import tempfile
import unicodedata
from collections.abc import Callable
from datetime import datetime
from pathlib import Path
from time import time_ns
from typing import Any, Literal
from uuid import UUID, uuid4

from wcwidth import iter_graphemes

from ._input_attachments import ComposedInput, Input, composed_digest
from ._prompt_text import PROMPT_LIMIT, trim_prompt, valid_prompt
from ._question_files import prompt_files
from ._question_history import QuestionFiles


def replace_file(path: Path, *parts: bytes, exclusive: bool = False) -> bool:
    descriptor, name = tempfile.mkstemp(prefix=".worker-", dir=path.parent)
    try:
        with os.fdopen(descriptor, "wb") as stream:
            for part in parts:
                stream.write(part)
            stream.flush()
            os.fsync(stream.fileno())
        if exclusive:
            try:
                os.link(name, path)
            except FileExistsError:
                return False
        else:
            os.replace(name, path)
        directory = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
        return True
    finally:
        Path(name).unlink(missing_ok=True)


def _encode(value: Any) -> bytes:
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode()


def _digest(value: Any) -> str:
    return hashlib.sha256(_encode(value)).hexdigest()


def question_queue_digest(entry: dict[str, Any]) -> str:
    # The native payload includes ordinary files by stable path. A replacement
    # can reuse that path with different sealed bytes.
    files = [part["sha256"] for _, part in prompt_files(entry.get("attachment_input", {}))]
    payload = entry["payload_sha256"]
    return _digest([payload, files]) if files else payload


def editor_text(text: str) -> bool:
    return "\0" not in text and all(unicodedata.category(char) != "Cs" for char in text)


def citation_text(text: str) -> bool:
    return all(char in "\t\n\v\f\r\u0085" or unicodedata.category(char) not in ("Cc", "Cs") for char in text)


_SOURCE_TEXT = frozenset((
    "kind", "paneId", "scope", "provider", "thread", "nativeThread", "originThread", "account",
    "turn", "item", "itemKind", "cutoff", "worktree", "baseOid", "oldPath", "newPath", "hunk",
    "asideId", "exchangeId",
))
_SOURCE_COUNTS = frozenset(("projection", "oldStart", "oldCount", "newStart", "newCount"))


def _units16(text: str) -> int:
    return len(text.encode("utf-16-le")) // 2


def valid_review_comment(quote: dict[str, Any]) -> bool:
    """The shape and bounds of one code quote. Its source reader already verified the lines."""
    if quote.keys() - {"oldPath"} != {
        "id", "workspace", "repository", "source", "revision", "path", "start", "end", "excerpt", "comment",
    }:
        return False
    source, start, end = quote["source"], quote["start"], quote["end"]
    words = [quote[k] for k in ("id", "workspace", "repository", "revision", "excerpt", "comment")]
    paths = [quote[k] for k in ("path", "oldPath") if k in quote]
    if (
        not all(isinstance(value, str) and citation_text(value) for value in (*words, *paths))
        or not isinstance(source, dict)
        or source.keys() - _SOURCE_TEXT - _SOURCE_COUNTS - {"code"}
        or not all(isinstance(source[k], str) and citation_text(source[k]) for k in source.keys() & _SOURCE_TEXT)
        or not all(type(source[k]) is int for k in source.keys() & _SOURCE_COUNTS)
        or not all(
            isinstance(point, dict) and point.keys() == {"side", "line"}
            and type(point["line"]) is int and point["line"] > 0
            for point in (start, end)
        )
    ):
        return False
    origin = source.get("code")
    if not isinstance(origin, dict) or origin.keys() - {
        "reader", "workspaceCwd", "worktree", "diffBase", "workId", "turn", "cursor", "file", "checkout", "start", "end"
    } or origin.get("reader") not in ("workspace-file", "workspace-diff", "edits", "checkout", "diff"):
        return False
    for endpoint in (origin.get("start"), origin.get("end")):
        if not isinstance(endpoint, dict) or endpoint.keys() != {"block", "byte"} or not (
            type(endpoint["block"]) is int and type(endpoint["byte"]) is int and endpoint["block"] > 0 and endpoint["byte"] >= 0
        ):
            return False
    sides = start["side"], end["side"]
    match source.get("kind"):
        case "working-file":
            placed = sides == ("file", "file")
        case "diff" | "checkout":
            placed = all(side in ("old", "new") for side in sides)
        case "item":
            placed = all(side in ("old", "new") for side in sides) and all(
                source.get(k) for k in ("thread", "turn", "item")
            )
        case _:
            return False
    return bool(
        placed
        and (sides[0] != sides[1] or end["line"] >= start["line"])
        and re.fullmatch(r"[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}", quote["id"])
        and re.fullmatch(r"[0-9a-f]{64}", quote["revision"])
        and os.path.isabs(quote["workspace"])
        and (not quote["repository"] or os.path.isabs(quote["repository"]))
        and all(
            path and not any(unicodedata.category(ch) == "Cc" for ch in path)
            and all(name not in ("", ".", "..") for name in path.split("/"))
            for path in paths
        )
        and quote["comment"].strip()
        and _units16(quote["comment"]) <= 16_000
        and _units16(quote["excerpt"]) <= 32_000
    )


class EditorTooLarge(ValueError):
    pass


def check_editor_size(parts: list[dict[str, Any]]) -> None:
    from ._thread_pulls import pull_prompt

    # Match the gateway expansion before the atomic edit. The opaque terminal
    # handle has fixed width, regardless of what its hash contains.
    chunks = []
    citations = 0
    for part in parts:
        if "text" in part:
            chunks.append(part["text"])
        elif "pullRequest" in part:
            chunks.append(pull_prompt(part["pullRequest"]))
        elif "citation" in part:
            c = part["citation"]
            citations += 1
            heading = f"[{citations}]"
            if c["parts"][0]["source"]["kind"] == "terminal":
                heading += " terminal t-" + "0" * 16 + " pane " + c["parts"][0]["source"]["paneId"]
            chunks.append(("\n" if any(chunks) else "") + heading + "\n> " + c["text"].replace("\n", "\n> ") + "\n")
        else:
            q = part["reviewComment"]
            start, end = q["start"], q["end"]
            path = q.get("oldPath") if start["side"] == "old" else ""
            side = start["side"] + " " if start["side"] != "file" else ""
            if start["side"] != end["side"]:
                position = f'{side}{start["line"]} → {end["side"]} {end["line"]}'
            elif start["line"] == end["line"]:
                position = f'{side}line {start["line"]}'
            else:
                position = f'{side}lines {start["line"]}–{end["line"]}'
            lines = [(path or q["path"]) + " · " + position, "workspace " + q["workspace"]]
            if q.get("repository"):
                lines.append("repository " + q["repository"])
            source = q["source"]
            scope = " ".join(source[k] for k in ("kind", "scope", "baseOid", "turn", "item") if source.get(k))
            lines.extend(["source " + scope, "revision " + q["revision"]])
            if q.get("oldPath") and q["oldPath"] != q["path"]:
                lines.append(q["oldPath"] + " → " + q["path"])
            count = q["excerpt"].count("\n") + 1
            lines.extend([f'excerpt · {count} {"line" if count == 1 else "lines"}', q["excerpt"], "comment", q["comment"], ""])
            chunks.append("\n".join(lines))
    if (trimmed := trim_prompt("".join(chunks))) and not valid_prompt(trimmed):
        raise EditorTooLarge("editor exceeds the prompt length limit")
    if len(_encode(parts)) > 2 * 6 * PROMPT_LIMIT + 65_536:
        raise EditorTooLarge("editor exceeds the request limit")


def segment_units(segments: list[dict[str, Any]]) -> list[str | dict[str, Any]]:
    units: list[str | dict[str, Any]] = []
    for part in segments:
        if not isinstance(part, dict):
            raise ValueError("invalid editor segment")
        if part.keys() == {"text"} and isinstance(part["text"], str):
            if not editor_text(part["text"]):
                raise ValueError("invalid editor text")
            units.extend(iter_graphemes(part["text"]))
        elif part.keys() == {"pullRequest"} and isinstance(part["pullRequest"], dict):
            pr = part["pullRequest"]
            if set(pr) - {"updatedAt", "remark"} != {"number", "url", "title", "headBranch", "baseBranch", "state", "isDraft"}:
                raise ValueError("invalid pull request context")
            fields = (pr[k] for k in ("title", "url", "headBranch", "baseBranch"))
            if (
                type(pr["number"]) is not int or pr["number"] <= 0
                or type(pr["isDraft"]) is not bool or pr["state"] not in ("open", "closed", "merged")
                or not all(isinstance(value,str) and value.strip() and len(value) <= 2048 and
                    all(unicodedata.category(ch) != "Cc" for ch in value) for value in fields)
                or not (url := re.fullmatch(r"https://github\.com/[A-Za-z0-9_-]+/([A-Za-z0-9._-]+)/pull/([1-9][0-9]*)",pr["url"]))
                or url[1] in (".","..") or url[2] != str(pr["number"])
                or "updatedAt" in pr and (not isinstance(pr["updatedAt"], str) or datetime.fromisoformat(pr["updatedAt"]).tzinfo is None)
            ):
                raise ValueError("invalid pull request context")
            if "remark" in pr:
                from ._thread_pulls import valid_remark
                if not valid_remark(pr["url"], pr["remark"]):
                    raise ValueError("invalid pull request remark")
            units.append(part)
        elif part.keys() == {"reviewComment"} and isinstance(part["reviewComment"], dict):
            if not valid_review_comment(part["reviewComment"]):
                raise ValueError("invalid code quote")
            units.append(part)
        elif part.keys() == {"citation"} and isinstance(part["citation"], dict):
            citation = part["citation"]
            scope = citation.get("workId", "")
            if (
                citation.keys() - {"workId"} != {"id", "text", "parts", "route"}
                or not isinstance(scope, str)
                or len(scope.encode()) > 256
                or "\0" in scope
                or not isinstance(citation["id"], str)
                or not isinstance(citation["text"], str)
                or not citation["text"]
                or not citation_text(citation["text"])
                or not isinstance(citation["parts"], list)
                or not citation["parts"]
            ):
                raise ValueError("invalid editor citation")
            units.append(part)
        else:
            raise ValueError("invalid editor segment")
    return units


def compact(units: list[str | dict[str, Any]]) -> list[dict[str, Any]]:
    parts: list[dict[str, Any]] = []
    text: list[str] = []
    for unit in units:
        if isinstance(unit, str):
            text.append(unit)
        else:
            if text:
                parts.append({"text": "".join(text)})
                text.clear()
            parts.append(unit)
    if text:
        parts.append({"text": "".join(text)})
    return parts


GOAL_REPLACEMENT_UNCONFIRMED = "previous_goal_cleared_new_goal_unconfirmed"


class ReviewInputs:
    """One event-loop owner atomically commits the draft and its input receipts."""

    def __init__(
        self,
        path: Path,
        thread: str,
        close: Callable[[], None],
        *,
        account: str,
        native_thread: str,
        recover: bool = True,
        keep_upload: Callable[[str, list[dict[str, Any]], list[dict[str, Any]]], None] | None = None,
    ) -> None:
        self.after_save: Callable[[], None] | None = None
        self.editing_prompt = False
        self.path, self.close = path, close
        self.account = account
        self.keep_upload = keep_upload
        if path.exists():
            data = json.loads(path.read_bytes())
            if data["thread"] != thread or data.get("nativeThread") != native_thread:
                raise ValueError("managed conversation changed")
        else:
            data = {
                "thread": thread,
                "nativeThread": native_thread,
                "editor": {"id": str(uuid4()), "revision": 1, "segments": []},
                "edits": {},
                "entries": {},
            }
        self.data = data
        self.entries: dict[str, dict[str, Any]] = data["entries"]
        self.editor: dict[str, Any] = data["editor"]
        self.epoch = str(uuid4())
        if not recover:
            return  # The host owns an exited writer's ledger only for a scoped cancellation.
        pending = self.editor.get("pending")
        for entry in self.entries.values():
            entry.pop("stopping_goal_turn", None)
            if (entry["state"] == "queued" and entry.get("message_question")
                    and "question_original_sha256" not in entry and "queue_revision" not in entry):
                entry["question_original_sha256"] = question_queue_digest(entry)
            staged = entry.get("attachment_input", {})
            if (
                entry["state"] in ("claimed", "queued")
                and not (entry.get("start_dispatched") or entry.get("steer_root"))
                and any(prompt_files(staged))
            ):
                # This generation never crossed the native write boundary.
                QuestionFiles(path.parent, account).abandon(staged["thread"], staged["action_id"])
            if entry["state"] != "claimed":
                continue
            if not entry.get("dispatch_epoch") and entry.get("input_mode") and not (
                entry.get("start_dispatched") or entry.get("steer_root") or entry.get("goal_dispatched")
            ):
                if entry.get("queue_revision") and entry.get("home"):
                    self.settle(entry["action_id"], "refused", reason="not_dispatched")
                    continue
                entry.update(state="refused", reason="not_dispatched")
                entry.pop("attachment_input", None)
            else:
                entry.update(state="unknown")
                if entry.get("previous_goal_cleared"):
                    entry["reason"] = GOAL_REPLACEMENT_UNCONFIRMED
                if entry.get("recalling"):
                    entry["reason"] = "recall_unconfirmed"
            if not entry.get("queued") or entry["state"] != "unknown":
                entry.pop("payload", None)
        # Older and interactive queues retain their existing manual-resume policy.
        # An explicit pause is never cleared by opening a replacement.
        for entry in self.entries.values():
            if entry["state"] == "queued" and entry.get("orchestration_mode") != "independent":
                entry["restart_paused"] = True
        if pending and (entry := self.entries.get(pending["id"])):
            self._finish_editor(pending["id"], entry["state"])
        self.save()

    def save(self) -> None:
        try:
            replace_file(self.path, _encode(self.data))
            if self.after_save:
                self.after_save()
        except OSError:
            self.close()
            raise

    def snapshot(self) -> dict[str, Any]:
        editor = dict(self.editor)
        if pending := editor.pop("pending", None):
            editor.update(
                pending=pending["id"],
                pendingClaimed=pending["claimed"],
                pendingMode=pending["mode"],
                pendingRoot=pending["root"],
            )
        return editor

    def replace(
        self,
        start: int,
        end: int,
        segments: list[dict[str, Any]],
        caret: int,
        references: list[dict[str, str]] | None = None,
    ) -> int:
        if self.editing_prompt:
            raise ValueError("an earlier prompt is being restored")
        before = segment_units(self.editor["segments"])
        inserted = segment_units(segments)
        if not 0 <= start <= end <= len(before):
            raise ValueError("invalid editor range")
        parts = compact([*before[:start], *inserted, *before[end:]])
        if not 0 <= caret <= len(segment_units(parts)):
            raise ValueError("invalid editor caret")
        check_editor_size(parts)
        # Keep the immutable selected record only while its link remains in
        # the composed text. A pasted URI carries no record or read permission.
        text = "".join(segment.get("text", "") for segment in parts)
        old = self.editor.get("threadReferences", [])
        refs = {
            r["contextId"]: r
            for r in old
            if f"](skid-context://v1/thread/{r['contextId']})" in text
        }
        for ref in references or ():
            if (
                not isinstance(ref, dict)
                or set(ref) != {"contextId", "title", "environmentId", "threadId"}
                or not all(isinstance(v, str) and v for v in ref.values())
            ):
                raise ValueError("invalid conversation reference")
            ident = ref["contextId"]
            if (
                str(UUID(ident)) != ident
                or str(UUID(ref["threadId"])) != ref["threadId"]
                or f"](skid-context://v1/thread/{ident})" not in text
                or (ident in refs and refs[ident] != ref)
            ):
                raise ValueError("conversation reference changed")
            refs[ident] = ref
        if len(refs) > 64:
            raise ValueError("too many conversation references")
        selected = list(refs.values())
        self.editor["caret"] = caret
        if parts != self.editor["segments"] or selected != old:
            self.editor.update(revision=self.editor["revision"] + 1, segments=parts)
            if selected:
                self.editor["threadReferences"] = selected
            else:
                self.editor.pop("threadReferences", None)
            self.editor.pop("unknownAction", None)
            if start == 0 and end == len(before) and before:
                self.editor.pop("recalledInput", None)
            pending = self.editor.get("pending")
            if pending and not pending["claimed"]:
                self._cancel(pending["id"])
        return caret

    def edit_receipt(self, edit_id: str, epoch: str, request: dict[str, Any]) -> dict[str, Any] | None:
        # Match the original request even when another edit has advanced the live editor.
        previous = self.data["edits"].get(edit_id)
        if previous is None:
            if request.get("editor") != self.editor["id"]:
                return {"state": "conflict", "editor": self.snapshot()}
            return None
        if previous["digest"] != _digest([epoch, request]):
            return {"state": "conflict", "editor": self.snapshot()}
        return {k: v for k, v in previous.items() if k != "digest"} | {
            "editor": self.snapshot()
        }

    def edit(self, edit_id: str, epoch: str, request: dict[str, Any]) -> dict[str, Any]:
        if previous := self.edit_receipt(edit_id, epoch, request):
            return previous
        if epoch != self.epoch or request["expectedRevision"] != self.editor["revision"]:
            return {"state": "conflict", "editor": self.snapshot()}
        if (
            self.claimed()
            or request.get("requireIdle") is True
            and (self.editor.get("pending") or self.editor.get("unknownAction"))
        ):
            return {"state": "pending", "editor": self.snapshot()}
        revision = self.editor["revision"]
        groups = None
        if "attach" in request or "removeAttachment" in request or request.get("clearAttachments") is True:
            if self.editing_prompt:
                raise ValueError("an earlier prompt is being restored")
            groups = list(self.editor.get("restoredFiles", []))
            if request.get("clearAttachments") is True:
                if request.get("requireIdle") is not True or "attach" in request or "removeAttachment" in request:
                    raise ValueError("invalid editor file clear")
                groups = []
            elif upload := request.get("attach"):
                if self.keep_upload is None or "removeAttachment" in request:
                    raise ValueError("file upload unavailable")
                ident, files = upload["upload"], upload["files"]
                if str(UUID(ident)) != ident or ident == edit_id or not files or any(g["source"] == ident for g in groups):
                    raise ValueError("invalid file upload")
                parked = [f for g in groups for i, f in enumerate(g["files"]) if i not in g.get("removed", [])]
                self.keep_upload(ident, files, parked)
                groups.append({"edit": edit_id, "source": ident, "files": files})
            else:
                part = request["removeAttachment"]
                group = next((g for g in groups if g["edit"] == part["edit"] and g["source"] == part["action"]), None)
                index = part["index"]
                if group is None or not 0 <= index < len(group["files"]) or index in group.get("removed", []):
                    return {"state": "conflict", "editor": self.snapshot()}
                removed = sorted([*group.get("removed", []), index])
                if len(removed) == len(group["files"]):
                    groups.remove(group)
                else:
                    groups[groups.index(group)] = {**group, "removed": removed}
        caret = self.editor.get("caret", 0)
        if groups is None or request["start"] or request["end"] or request["segments"] or request.get("threadReferences"):
            caret = self.replace(
                request["start"], request["end"], request["segments"], request["caret"], request.get("threadReferences"),
            )
        if groups is not None:
            self.editor["restoredFiles"] = groups
            self.editor["revision"] = revision + 1
            self.editor.pop("unknownAction", None)
            if pending := self.editor.get("pending"):
                self._cancel(pending["id"])
        outcome = {"state": "applied", "caret": caret, "applied_revision": self.editor["revision"]}
        self.data["edits"][edit_id] = {"digest": _digest([epoch, request]), **outcome}
        self.save()
        return {**outcome, "editor": self.snapshot()}

    def claimed(self) -> bool:
        return self.editor.get("pending", {}).get("claimed", False)

    def prepare(self, action: str, mode: str, root: str) -> None:
        if current := self.editor.get("pending"):
            self._cancel(current["id"])
        pending = {
            "id": action,
            "revision": self.editor["revision"],
            "mode": mode,
            "root": root,
            "claimed": False,
        }
        self.editor["pending"] = pending
        self.save()

    def pending(self, action: str) -> dict[str, Any] | None:
        pending = self.editor.get("pending")
        if pending and pending["id"] == action:
            return pending
        return None

    def abandon_pending(self, action: str) -> None:
        if (pending := self.pending(action)) and not pending["claimed"]:
            self._cancel(action)
            self.save()

    def _cancel(self, action: str) -> None:
        self.editor.pop("pending")
        self.entries[action] = {
            "state": "refused",
            "reason": "draft_kept",
            "cancelled": True,
            "thread": self.data["thread"],
        }

    def reserve(self, request: dict[str, Any]) -> tuple[dict[str, Any], bool]:
        action = request["action_id"]
        fingerprint = _digest(request)
        if action in self.entries:
            entry = self.entries[action]
            if entry.get("cancelled"):
                if (
                    request.get("op") != "review-input"
                    or request.get("scope") != "main"
                    or request["thread"] != entry["thread"]
                ):
                    return {"state": "conflict", "reason": "action_changed"}, False
                # Cancellation precedes the host's immutable execution claim.
                # Bind that claim to the refusal without reserving the draft.
                entry.update(
                    digest=fingerprint,
                    action_id=action,
                    request_digest=request["digest"],
                    epoch=request["epoch"],
                )
                entry.pop("cancelled")
                self.save()
                return entry, False
            if fingerprint != entry["digest"]:
                return {"state": "conflict", "reason": "action_changed"}, False
            return entry, False
        entry = self.entries[action] = {
            "digest": fingerprint,
            "state": "claimed",
            "thread": request["thread"],
        }
        if digest := request.get("digest"):
            entry.update(action_id=action, request_digest=digest, epoch=request["epoch"])
        if request.get("op") == "review-input":
            entry["input_mode"] = request["mode"]
            if "expected_workspace" in request:
                entry["expected_workspace"] = request["expected_workspace"]
            if kind := request.get("orchestration_mode"):
                entry["orchestration_mode"] = kind
                if provenance := request.get("orchestration_provenance"):
                    entry["orchestration_provenance"] = provenance
            if author := request.get("author"):
                entry["author"] = author
            if group := request.get("message_question"):
                entry["message_question"] = group
            if request.get("automatic"):
                entry["automatic"] = request["automatic"]
            if "output_schema" in request:
                entry["output_schema"] = request["output_schema"]
            if self.account:
                entry["input_account"] = self.account
        if request.get("operation") in ("project.promote", "session.restart"):
            entry["operation"] = request["operation"]
        if request.get("op") == "interaction-answer":
            if "question_file_count" in request:
                entry["question_file_count"] = request["question_file_count"]
                entry["question_image_bytes"] = request["question_image_bytes"]
                entry["question_source"] = request["question_source"]
                entry["question_names"] = request["question_names"]
            entry.update(
                interaction_id=request["interaction_id"],
                native_id=request["native_id"],
                work_id=request["work_id"],
            )
        if request.get("want_result") is True:
            entry["want_result"] = True
        if home := request.get("home"):
            entry["home"] = home
        if request.get("scope") == "main":
            pending = self.editor.get("pending")
            if (
                request.get("epoch") != self.epoch
                or request.get("editor_revision") != self.editor["revision"]
                or self.editor.get("unknownAction") is not None
                or pending is not None
                and pending["id"] != action
            ):
                entry.update(state="refused", reason="editor_changed")
                self.save()
                return entry, False
            self.editor["pending"] = {
                "id": action,
                "revision": self.editor["revision"],
                "mode": request["mode"],
                "root": request.get("observed_root", ""),
                "claimed": True,
            }
        self.save()
        return entry, True

    def answer(
        self,
        request: dict[str, Any],
        prompt: dict[str, Any] | None,
        deliver: Callable[[], str],
        *,
        file_source: tuple[str, str] | None = None,
    ) -> dict[str, Any]:
        action = request["action_id"]
        fingerprint = _digest({**request, "op": "interaction-answer"})
        if prior := self.entries.get(action):
            if (
                prior.get("interaction_id") != request["interaction_id"]
                or prior.get("request_digest") != fingerprint
            ):
                return {"state": "changed"}
            if prior["state"] == "refused" and request["op"] == "interaction-answer":
                return {"state": prior["reason"]}
            return self.receipt(prior)
        if request["op"] == "interaction-answer-observe":
            return {"state": "missing"}
        if (
            prompt is None
            or request["epoch"] != self.epoch
            or request["thread"] != self.data["thread"]
        ):
            return {"state": "changed"}
        parts = request.get("attachments", [])
        if "attachments" in request and (
            not isinstance(parts, list) or not parts or len(parts) > 100
            or any(
                not isinstance(p, dict) or p.get("kind") not in ("image", "file")
                or not isinstance(p.get("name"), str) or not p["name"]
                or type(p.get("length")) is not int or p["length"] <= 0
                for p in parts
            )
        ):
            return {"state": "invalid"}
        image_bytes = sum(p["length"] for p in parts if p["kind"] == "image")
        if parts:
            request_id = prompt.get("request_id")
            if not request_id or file_source is None:
                return {"state": "invalid"}
            previous = [
                entry for entry in self.entries.values()
                if entry.get("epoch") == self.epoch and entry.get("native_id") == request_id
                and entry["state"] != "refused"
            ]
            count = len(parts) + sum(e.get("question_file_count", 0) for e in previous)
            if (
                count > 100
                or image_bytes + sum(e.get("question_image_bytes", 0) for e in previous) > 80 << 20
            ):
                return {"state": "invalid"}
        entry, _ = self.reserve(
            {
                **request,
                "digest": fingerprint,
                "native_id": prompt.get("request_id", ""),
                "work_id": prompt.get("work_id", ""),
                **(
                    {
                        "question_file_count": len(parts),
                        "question_image_bytes": image_bytes,
                        "question_source": file_source,
                        "question_names": [part["name"] for part in parts],
                    }
                    if parts
                    else {}
                ),
            }
        )
        state = deliver()
        if state != "recorded":
            self.settle(action, "refused", reason=state)
            return {"state": state}
        self.settle(action, "recorded")
        return self.receipt(entry)

    def answer_disposition(
        self,
        request_id: str,
        state: Literal["submitted", "closed"],
        refresh_files: Callable[[], None] | None = None,
    ) -> None:
        """Settle only the fields recorded for this native request in this worker epoch."""
        if not request_id:
            return
        changed = False
        for entry in self.entries.values():
            if (
                entry["state"] == "recorded"
                and entry.get("epoch") == self.epoch
                and entry.get("native_id") == request_id
            ):
                if state == "submitted" and (source := entry.get("question_source")):
                    QuestionFiles(self.path.parent, self.account).submitted(
                        source[0],
                        source[1],
                        entry["thread"],
                        entry["action_id"],
                        request_id,
                        enumerate(entry["question_names"]),
                    )
                    if refresh_files is not None:
                        refresh_files()
                entry["state"] = state
                changed = True
        if changed:
            self.save()

    def bind_attachments(self, action: str, request: dict[str, Any], prompt: ComposedInput) -> None:
        self.entries[action].update(
            attachment_input={
                k: request[k]
                for k in (
                    "session_protocol",
                    "scope",
                    "action_id",
                    "epoch",
                    "thread",
                    "brief",
                    "message_question",
                    "attachments",
                )
                if k in request
            },
            payload_sha256=composed_digest(prompt),
        )
        self.save()

    def claim_queued(self, action: str, scope: dict[str, Any] | None) -> bool:
        """The journal's sole writer takes the first dispatch claim before yielding."""
        entry = self.entries[action]
        if entry["state"] != "queued" or entry.get("dispatch_epoch"):
            return False
        if scope is None or scope != entry.get("dispatch_scope"):
            self.settle(action, "refused", reason="dispatch_scope_changed")
            return False
        entry.update(state="claimed", dispatch_epoch=self.epoch)
        self.save()
        return True

    def admit_queue(
        self, action: str, text: Input, *, first: bool = False, dispatch_scope: dict[str, Any] | None = None
    ) -> None:
        order = self.data.get("next_queue", 0) + 1
        self.data["next_queue"] = order
        if first:
            order = min((r["queue_order"] for _, r in self.queued()), default=order) - 1
        entry = self.entries[action]
        entry.update(
            state="queued",
            queued=True,
            queue_order=order,
        )
        if dispatch_scope is not None:
            entry["dispatch_scope"] = dispatch_scope
        if isinstance(text, str):
            entry.update(payload=text, payload_sha256=composed_digest(text))
        if entry.get("message_question") and "question_original_sha256" not in entry:
            entry["question_original_sha256"] = question_queue_digest(entry)
        if self.pending(action):
            entry["queued_editor"] = {
                "revision": self.editor["revision"] + 1,
                "segments": self.editor["segments"],
            }
            if source := self.editor.get("recalledInput"):
                entry["queued_editor"]["recalledInput"] = source
        self._finish_editor(action, "queued")
        self.save()

    def queued(self) -> list[tuple[str, dict[str, Any]]]:
        pending = (
            (ident, entry)
            for ident, entry in self.entries.items()
            if entry.get("queued")
            and entry["state"] in ("queued", "claimed", "unknown")
            and not ((entry.get("goal_clear") or entry.get("goal_control")) and entry["state"] == "unknown")
            and not entry.get("accepted_item")
        )
        return sorted(pending, key=lambda item: item[1]["queue_order"])

    def queued_note(self, action: str) -> bool:
        entry = self.entries[action]
        # The gateway assigns a home to main messages and private notes.
        # Main queue admission always also saves the shared editor segments.
        return bool(entry.get("home") and "queued_editor" not in entry)

    def draft_occupied(self) -> bool:
        return bool(
            self.editor["segments"]
            or self.editor.get("restoredFiles")
            or self.editor.get("recalledInput")
            or self.editor.get("pending")
            or self.editor.get("unknownAction")
            or self.data.get("ttyLater")
        )

    def _keep_queue_recovery(self, entry: dict[str, Any]) -> None:
        if not entry.get("queue_revision") or not entry.get("home") or "queue_text" not in entry:
            return
        staged = entry.get("attachment_input", {})
        entry["queue_recovery"] = {
            "message": {
                "text": entry["queue_text"], "digest": entry["queue_revision"],
                "model": entry.get("queue_model", ""),
                "attachments": staged.get("attachments", []),
                "threadReferences": entry.get("thread_references", []),
            },
            "upload": staged.get("upload_id", staged.get("action_id", "")),
            "textChanged": entry.get("queue_text_changed", False),
            **({"segments": entry.get("queued_editor", {}).get("segments", entry.get("source_segments", []))}
               if entry.get("source_offsets") else {}),
        }

    def recall(self, action: str, target: str, revision: int, witness: str, *, note: bool) -> bool:
        """Publish both receipts and the editable input in one save."""
        entry = self.entries[target]
        receipt = self.entries[action]
        receipt.update(state="applied", native_id=witness)
        entry.pop("recalling", None)
        self._keep_queue_recovery(entry)
        if note:
            receipt["reason"] = "note_kept"
            self.settle(target, "interrupted", reason="queue_recalled")
            return False
        segments = entry.get("queued_editor", {}).get("segments")
        if segments is None:
            text = entry.get("payload") or entry.get("attachment_input", {}).get("brief", "")
            segments = [{"text": text}] if text else []
        restored = self.editor["revision"] == revision and not self.draft_occupied()
        if restored:
            self._restore_draft(target, segments)
        else:
            entry["recalled_draft"] = segments
            receipt["reason"] = "draft_kept"
        self.settle(target, "interrupted", reason="queue_recalled")
        return restored

    def restore_recalled(self, action: str, target: str) -> bool:
        source = self.entries.get(target, {})
        if "recalled_draft" not in source:
            self.settle(action, "refused", reason="draft_unavailable")
            return False
        if self.draft_occupied():
            self.settle(action, "refused", reason="draft_occupied")
            return False
        self._restore_draft(target, source.pop("recalled_draft"))
        self.entries[action]["native_id"] = "skid-draft/" + target
        self.settle(action, "applied")
        return True

    def _restore_draft(self, action: str, segments: list[dict[str, Any]]) -> None:
        self.editor.update(revision=self.editor["revision"] + 1, segments=segments)
        self.editor.pop("recalledInput", None)
        entry = self.entries[action]
        self.editor["caret"] = len(segment_units(segments))
        if recovery := entry.get("queue_recovery"):
            if files := recovery["message"]["attachments"]:
                self.editor["restoredFiles"] = [{"edit": action, "source": action, "files": files}]
        refs = entry.get("thread_references", [])
        if refs:
            self.editor["threadReferences"] = refs
        else:
            self.editor.pop("threadReferences", None)
        if entry.get("home") and (refs or entry.get("fresh_context")):
            self.editor["recalledInput"] = {"actionId": action}

    def settle(
        self,
        action: str,
        state: str,
        *,
        root: str = "",
        item: str = "",
        reason: str = "",
        attachments_consumed: bool = False,
    ) -> None:
        entry = self.entries[action]
        if state == "refused":
            self._keep_queue_recovery(entry)
        if state == "unknown" and entry.get("previous_goal_cleared"):
            reason = GOAL_REPLACEMENT_UNCONFIRMED
        if not entry.get("queued") or state not in ("claimed", "unknown"):
            entry.pop("payload", None)
        if state not in ("claimed", "unknown"):
            if state not in ("accepted", "steered") or attachments_consumed:
                staged = entry.pop("attachment_input", {})
                if staged and attachments_consumed:
                    entry["attachments_consumed"] = True
                if (upload := staged.get("upload_id")) and (
                    attachments_consumed or reason == "queue_removed"
                    or state == "refused" and not entry.get("queue_recovery")
                ):
                    self.entries[upload]["queue_upload_released"] = True
            draft = entry.pop("queued_editor", None)
            if state == "refused" and draft:
                if self.editor["revision"] == draft["revision"] and not self.draft_occupied():
                    self._restore_draft(action, draft["segments"])
                    if (source := draft.get("recalledInput")) and not entry.get("queue_recovery"):
                        self.editor["recalledInput"] = source
                else:
                    entry["recalled_draft"] = draft["segments"]
            if state in ("accepted", "steered", "refused", "interrupted"):
                entry.pop("queue_text", None)
        entry.update(state=state)
        if root:
            entry["actual_root"] = root
        if item:
            entry["accepted_item"] = item
            if entry.get("input_mode"):
                entry.setdefault("admitted_at_ms", time_ns() // 1_000_000)
        if reason:
            entry["reason"] = reason
        else:
            entry.pop("reason", None)
        self._finish_editor(action, state)
        self.save()

    def finish_attachments(self, action: str, root: str) -> None:
        entry = self.entries[action]
        if (
            entry["state"] in ("accepted", "steered")
            and entry.get("actual_root") == root
            and entry.get("accepted_item")
            and (staged := entry.pop("attachment_input", None))
        ):
            entry["attachments_consumed"] = True
            if upload := staged.get("upload_id"):
                self.entries[upload]["queue_upload_released"] = True
            self.save()

    def _finish_editor(self, action: str, state: str) -> None:
        if state == "claimed":
            return
        pending = self.pending(action)
        if pending is None:
            return
        if (
            state in ("accepted", "steered", "queued", "applied", "unknown")
            and self.editor["revision"] == pending["revision"]
            and self.data.get("closing", {}).get("state") not in ("pending", "unresolved")
        ):
            self.editor.update(revision=self.editor["revision"] + 1, segments=[], caret=0)
            self.editor.pop("threadReferences", None)
            self.editor.pop("recalledInput", None)
            self.editor.pop("restoredFiles", None)
        self.editor.pop("pending")
        if state == "unknown":
            self.editor["unknownAction"] = action

    @staticmethod
    def receipt(entry: dict[str, Any]) -> dict[str, Any]:
        receipt = {
            k: entry[k]
            for k in (
                "state",
                "actual_root",
                "accepted_item",
                "dispatch_epoch",
                "reason",
                "interaction_id",
                "native_id",
                "saved_fork_root",
            )
            if k in entry
        }
        if entry.get("queued") and not entry.get("orchestration_mode") and (
            entry["state"] == "claimed"
            or entry["state"] == "unknown"
            and entry.get("native_id")
            and not (entry.get("recalling") or entry.get("goal_control") or entry.get("goal_clear"))
        ):
            receipt["state"] = "queued"
        if "request_digest" in entry:
            receipt.update(
                action_id=entry["action_id"],
                digest=entry["request_digest"],
                epoch=entry["epoch"],
                thread=entry["thread"],
            )
        return receipt
