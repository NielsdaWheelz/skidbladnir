"""Return a confirmed native turn's original input to the shared editor."""

from __future__ import annotations

import asyncio
import hashlib
import json
import os
import shutil
import subprocess
from copy import copy, deepcopy
from pathlib import Path
from typing import TYPE_CHECKING, Any

from . import _prompt_checkpoint
from . import _provider_controls as native_controls
from ._input_attachments import attachment_sizes_fit
from ._worker_review import segment_units
from .errors import LaunchRefused, UnsupportedCapability

if TYPE_CHECKING:
    from ._app_history import AppHistory
    from .worker import Worker


def files_dir(results: Path, thread: str, action: str) -> Path:
    return results.parent / "review-passages" / "prompt-files" / thread / action


def _keep_files(directory: Path, staging: Path, files: list[dict[str, Any]]) -> None:
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    for index, part in enumerate(files):
        names = [f"{index}.input"]
        text = f"{index}.text"
        if part["kind"] == "file" and (staging / text).is_file():
            names.append(text)
        for name in names:
            source, kept = staging / name, directory / name
            try:
                os.link(source, kept)
            except FileExistsError:
                if not kept.samefile(source):
                    raise ValueError("the original attachment changed") from None

    fd = os.open(directory, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def keep_editor_upload(worker: Worker, upload: str, files: list[dict[str, Any]], parked: list[dict[str, Any]]) -> None:
    parts = parked + files
    images = sum(f["length"] for f in parts if f["kind"] == "image")
    inline = images + sum(f["length"] for f in parts if f["kind"] == "document")
    if not attachment_sizes_fit(parts) or worker.provider.attachment_provider == "Claude" and inline > 32 << 20:
        raise ValueError("shared draft attachment limit exceeded")
    _keep_files(
        files_dir(worker.results, worker.conversation.public, upload),
        worker.results.parent / "review-passages" / "attachments" / worker.socket_name / upload,
        files,
    )


async def capture(worker: Worker, action: str) -> None:
    history = worker.conversation.history
    entry = worker.inputs.entries[action]
    if (
        history is None
        or entry.get("automatic")
        or "output_schema" in entry
        or "authored_text" not in entry
    ):
        return
    draft = entry.get("queued_editor")
    if draft is None and worker.inputs.pending(action):
        draft = worker.inputs.editor
    body = entry.get("queue_text", entry["authored_text"])
    if draft is not None:
        segments = draft["segments"]
    else:
        segments = entry.get("source_segments", [{"text": body}] if body else [])
    files = entry.get("attachment_input", {}).get("attachments", [])
    if files:
        await asyncio.to_thread(
            _keep_files,
            files_dir(worker.results, history.thread, action),
            worker.results.parent / "review-passages" / "attachments" / worker.socket_name / entry["attachment_input"].get("upload_id", action),
            files,
        )
    data = {"segments": segments, "references": entry.get("thread_references", []), "files": files}
    snapshot = await asyncio.to_thread(
        _prompt_checkpoint.capture,
        worker.results,
        history.thread,
        worker.provider.review_workspace,
        worker.conversation.scope["account"],
        action,
    )
    if snapshot:
        data["checkpoint"] = snapshot
    with history.db:
        history.db.execute(
            "INSERT OR IGNORE INTO prompt_sources VALUES (?,?,?)",
            (action, history.session, json.dumps(data, ensure_ascii=False, separators=(",", ":"))),
        )


def _source(history: AppHistory, turn: str, item: str) -> tuple[str, dict[str, Any]] | None:
    row = history.db.execute(
        """SELECT p.action,p.draft FROM messages m JOIN authored a
           ON a.session=m.session AND a.turn=m.turn AND a.item=m.item
           JOIN prompt_sources p ON p.action=a.action AND p.session=m.session
           WHERE m.session=? AND m.turn=? AND m.item=? AND m.role='user'
           AND NOT EXISTS (SELECT 1 FROM messages prior WHERE prior.session=m.session
              AND prior.turn=m.turn AND prior.role='user' AND prior.sequence<m.sequence)
           AND NOT EXISTS (SELECT 1 FROM messages later WHERE later.sequence>m.sequence
              AND (later.session<>m.session OR later.kind='sessionBoundary'))""",
        (history.session, turn, item),
    ).fetchone()
    return (row[0], json.loads(row[1])) if row else None


def ready(worker: Worker) -> bool:
    return bool(
        worker.conversation.history
        and worker.provider.connected
        and not (
            worker.retiring
            or worker.turn
            or worker.steering
            or worker.provider.busy()
            or worker.provider.input_blocked()
            or worker.session.interaction
            or worker.inputs.editor.get("pending")
            or worker.inputs.queued()

            or worker.session_background_work()
        )
        and worker.provider.permits("message.edit")
    )


def same_visit(worker: Worker, history: AppHistory, native: str | None, epoch: object) -> bool:
    # Fresh context changes the native visit inside the same AppHistory object.
    return (
        worker.conversation.history is history
        and worker.provider.thread_id == native
        and history.native == native
        and worker.editor.epoch == epoch
    )


async def offer(
    worker: Worker,
    history: AppHistory,
    turn: str,
    item: str,
    checkouts: dict[tuple[str, str, str], bool],
) -> tuple[dict[str, Any], str] | None:
    if not ready(worker):
        return None
    selected = _source(history, turn, item)
    if not selected:
        return None
    data = selected[1]
    checkout = ""
    if (snapshot := data.get("checkpoint")) and any(
        member["tree"] for member in snapshot["members"]
    ):
        root = snapshot["root"]
        key = (root, snapshot["launch"], snapshot["registration"])
        if key not in checkouts:
            try:
                checkouts[key] = await asyncio.to_thread(
                    _prompt_checkpoint.available,
                    worker.results,
                    history.thread,
                    worker.conversation.scope["account"],
                    worker.provider.review_workspace,
                    snapshot,
                )
            except (OSError, ValueError, KeyError, TypeError):
                checkouts[key] = False
        if checkouts[key]:
            checkout = root
    if not ready(worker):
        return None
    return {"attachmentCount": len(data["files"]), "restoreFiles": bool(checkout)}, checkout


async def describe(
    worker: Worker, rows: list[dict[str, Any]], native: str | None, epoch: object
) -> list[dict[str, Any]]:
    history = worker.conversation.history
    if not history or not same_visit(worker, history, native, epoch) or not ready(worker):
        return rows
    checkouts: dict[tuple[str, str, str], bool] = {}
    shown = list(rows)
    for index, row in enumerate(rows):
        source = row["source"]
        if (
            source.get("thread") == native
            and not source.get("originThread")
            and source.get("itemKind") in ("user", "userMessage")
        ):
            selected = await offer(worker, history, source["turn"], source["item"], checkouts)
            if selected:
                shown[index] = {**row, "editFromHere": selected[0]}
    # Write caller-specific offers only onto the returned copy, including when
    # the projection cache reuses its retained native blocks across reads.
    return shown if same_visit(worker, history, native, epoch) and ready(worker) else rows


def _check_files(directory: Path, files: list[dict[str, Any]]) -> None:
    for index, descriptor in enumerate(files):
        with (directory / f"{index}.input").open("rb") as source:
            if (
                os.fstat(source.fileno()).st_size != descriptor["length"]
                or hashlib.file_digest(source, "sha256").hexdigest() != descriptor["sha256"]
            ):
                raise ValueError("the original attachment changed")


def recover(worker: Worker, history: AppHistory) -> None:
    """Project only cuts the provider acknowledged. Never repeat a chat or file mutation."""
    for action, entry in worker.inputs.entries.items():
        if entry["state"] != "unknown" or entry["thread"] != history.thread:
            continue
        row = history.db.execute(
            "SELECT native,prior_revision,editor,state,reason FROM prompt_rewinds WHERE action=? AND digest=?",
            (action, entry["digest"]),
        ).fetchone()
        if not row or entry.get("native_id", row[0]) != row[0]:
            continue
        native, prior, raw, state, reason = row
        editor = json.loads(raw)
        current = worker.inputs.editor
        if (current["id"], current["revision"]) == (editor["id"], prior):
            current.clear()
            current.update(editor)
        entry["native_id"] = native
        worker.inputs.settle(action, state, reason=reason)


async def discard_stale(worker: Worker, history: AppHistory) -> None:
    """Retire cut snapshots. Keep a file while a saved editor can still return it."""
    keep = {
        group["source"]
        for draft in (
            worker.inputs.editor,
            *(e.get("queued_editor", {}) for e in worker.inputs.entries.values()),
        )
        for group in draft.get("restoredFiles", [])
    }
    stale = history.db.execute(
        """SELECT p.action,p.draft,a.action FROM prompt_sources p LEFT JOIN authored a ON a.action=p.action
            WHERE NOT EXISTS(SELECT 1 FROM messages m WHERE m.session=a.session AND m.turn=a.turn AND m.item=a.item)
            AND NOT EXISTS(SELECT 1 FROM prompt_rewinds r WHERE r.source=p.action AND r.state<>'applied')"""
    ).fetchall()
    for action, raw, admitted in stale:
        if admitted is None and worker.inputs.entries.get(action, {}).get("state") not in {
            "refused",
            "invalid",
            "interrupted",
        }:
            continue
        original = json.loads(raw)
        try:
            if snapshot := original.pop("checkpoint", None):
                await asyncio.to_thread(_prompt_checkpoint.discard_refs, snapshot)
            directory = files_dir(worker.results, history.thread, action)
            if action not in keep and directory.is_dir():
                await asyncio.to_thread(shutil.rmtree, directory)
        except (OSError, subprocess.SubprocessError):
            continue
        with history.db:
            if action in keep:
                history.db.execute(
                    "UPDATE prompt_sources SET draft=? WHERE action=?",
                    (json.dumps(original), action),
                )
            else:
                history.db.execute("DELETE FROM prompt_sources WHERE action=?", (action,))


async def apply(worker: Worker, request: dict[str, Any]) -> None:
    action, item = request["action_id"], request["target_id"]
    args = request.get("arguments", {})
    if not (
        set(args) >= {"turnId", "restoreFiles"}
        and set(args)
        <= {
            "turnId",
            "restoreFiles",
            "draftRevision",
            "attachmentCount",
            "containsFile",
            "inlineBytes",
        }
        and isinstance(args["turnId"], str)
        and type(args["restoreFiles"]) is bool
        and type(args.get("draftRevision", 0)) is int
        and type(args.get("attachmentCount", 0)) is int
        and 0 <= args.get("attachmentCount", 0) <= 512
        and type(args.get("containsFile", False)) is bool
        and type(args.get("inlineBytes", 0)) is int
        and 0 <= args.get("inlineBytes", 0) <= 512 * (1 << 30)
    ):
        worker.inputs.settle(action, "invalid", reason="invalid_arguments")
        return
    history = worker.conversation.history
    if history is None or not ready(worker):
        worker.inputs.settle(
            action, "refused", reason="finish current work before editing a prompt"
        )
        return
    selected = _source(history, args["turnId"], item)
    if (
        not selected
        or args.get("draftRevision", worker.inputs.editor["revision"])
        != worker.inputs.editor["revision"]
    ):
        worker.inputs.settle(action, "refused", reason="the selected prompt or draft changed")
        return
    source, draft = selected
    snapshot = draft.get("checkpoint") if args["restoreFiles"] else None
    if args["restoreFiles"] and (
        not snapshot or request.get("verified_checkout") != snapshot["root"]
    ):
        worker.inputs.settle(
            action, "refused", reason="this prompt has no verified private worktree"
        )
        return
    editor = copy(worker.inputs)
    editor.editor = deepcopy(worker.inputs.editor)
    prior = len(segment_units(editor.editor["segments"]))
    insert = ([{"text": "\n\n"}] if prior and draft["segments"] else []) + draft["segments"]
    try:
        editor.replace(
            prior, prior, insert, prior + len(segment_units(insert)), draft["references"]
        )
    except ValueError:
        worker.inputs.settle(
            action, "refused", reason="the restored prompt would exceed the draft limit"
        )
        return
    parked = [file for group in editor.editor.get("restoredFiles", []) for i, file in enumerate(group["files"]) if i not in group.get("removed", [])]
    files = draft["files"]
    count = args.get("attachmentCount", len(parked)) + len(files)
    has_file = args.get("containsFile", any(f["kind"] == "file" for f in parked)) or any(
        f["kind"] == "file" for f in files
    )
    inline = args.get("inlineBytes", sum(f["length"] for f in parked if f["kind"] != "file"))
    inline += sum(f["length"] for f in files if f["kind"] != "file")
    if count > (100 if has_file else 512) or (
        worker.provider.attachment_provider == "Claude" and inline > 32 << 20
    ):
        worker.inputs.settle(
            action, "refused", reason="the restored attachments would exceed the draft limit"
        )
        return
    if draft["files"]:
        editor.editor.setdefault("restoredFiles", []).append(
            {"edit": action, "source": source, "files": draft["files"]}
        )
        if editor.editor["revision"] == worker.inputs.editor["revision"]:
            editor.editor["revision"] += 1
    lease = None
    cut_saved = False
    worker.retiring = action
    worker.inputs.editing_prompt = True
    try:
        try:
            await asyncio.to_thread(
                _check_files, files_dir(worker.results, history.thread, source), draft["files"]
            )
        except (OSError, ValueError):
            worker.inputs.settle(
                action, "refused", reason="the original attachments could not be restored"
            )
            return
        if snapshot:
            try:
                lease = await asyncio.to_thread(
                    _prompt_checkpoint.reserve,
                    worker.results,
                    history.thread,
                    worker.provider.review_workspace,
                    worker.conversation.scope["account"],
                    snapshot,
                    request["verified_checkout"],
                )
            except (ValueError, OSError, subprocess.SubprocessError, LaunchRefused) as error:
                reason = (
                    str(error)
                    if type(error) is ValueError
                    else "the checkout or its git index is busy"
                )
                worker.inputs.settle(action, "refused", reason=reason)
                return
        native, removed = await native_controls.require(worker.provider, native_controls.PromptRewind).rewind_prompt(args["turnId"], item)
        entry = worker.inputs.entries[action]
        entry["native_id"] = native
        # The chat result and returned draft survive a crash during the separate git effect.
        with history.db:
            history.discard_turns(removed)
            history.db.execute(
                "INSERT INTO prompt_rewinds VALUES (?,?,?,?,?,?,?,?)",
                (
                    action,
                    source,
                    entry["digest"],
                    native,
                    worker.inputs.editor["revision"],
                    json.dumps(editor.editor, ensure_ascii=False, separators=(",", ":")),
                    "unknown" if snapshot else "applied",
                    "chat rewound · file restore unconfirmed" if snapshot else "",
                ),
            )
        cut_saved = True
        worker.inputs.editor.clear()
        worker.inputs.editor.update(editor.editor)
        worker.inputs.save()
        if snapshot:
            try:
                await asyncio.to_thread(
                    _prompt_checkpoint.prepare,
                    worker.results,
                    history.thread,
                    worker.provider.review_workspace,
                    worker.conversation.scope["account"],
                    snapshot,
                )
            except (ValueError, OSError, subprocess.SubprocessError, LaunchRefused):
                state = "failed"
                reason = "chat rewound · files unchanged in " + ", ".join(
                    m["root"] for m in snapshot["members"]
                )
            else:
                unchanged, uncertain = await asyncio.to_thread(_prompt_checkpoint.restore, snapshot)
                parts = []
                if unchanged:
                    parts.append("files unchanged in " + ", ".join(unchanged))
                if uncertain:
                    parts.append("files unconfirmed in " + ", ".join(uncertain))
                state = "failed" if parts else "applied"
                reason = "chat rewound · " + " · ".join(parts) if parts else ""
            with history.db:
                history.db.execute(
                    "UPDATE prompt_rewinds SET state=?, reason=? WHERE action=?",
                    (state, reason, action),
                )
            worker.inputs.settle(action, state, reason=reason)
            return
        worker.inputs.settle(action, "applied")
    except UnsupportedCapability as error:
        worker.inputs.settle(action, "refused", reason=error.reason)
    except asyncio.CancelledError:
        worker.inputs.settle(action, "unknown", reason="outcome_unconfirmed")
        recover(worker, history)
        raise
    except Exception:
        worker.inputs.settle(action, "unknown", reason="outcome_unconfirmed")
        recover(worker, history)
    finally:
        if lease is not None:
            lease.close()
        worker.inputs.editing_prompt = False
        worker.retiring = None
        if cut_saved:
            await discard_stale(worker, history)
