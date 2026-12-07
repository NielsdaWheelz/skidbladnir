"""Edit a waiting run in the writer that owns its queue."""

from __future__ import annotations

import asyncio
from typing import TYPE_CHECKING, Any

from . import _provider_controls as native_controls
from ._input_attachments import attachment_sizes_fit, composed_digest
from ._prompt_text import compact_instructions, composer_command, trim_prompt, valid_brief
from ._workflow_output import workflow_prompt
from .codex_app_server import CodexAppServerResponseError
from .errors import (
    AgentRuntimeDefect,
    AgentRuntimeError,
    InvalidAgentRequest,
    UnsupportedCapability,
)

if TYPE_CHECKING:
    from .worker import Worker


def rich(entry: dict) -> bool:
    return not any(
        k in entry
        for k in ("automatic", "output_schema", "compact_thread", "goal_clear", "goal_control")
    )


def revision(entry: dict) -> str:
    return entry.get("queue_revision", entry["payload_sha256"])


async def models(worker: Worker) -> list[str]:
    grant = "settings.update" if worker.provider.attachment_provider == "Codex" else "model.set"
    if not worker.provider.permits(grant) or not worker.provider.permits("send"):
        return []
    try:
        async with asyncio.timeout(3):
            return await native_controls.require(worker.provider, native_controls.ModelSelection).models()
    except (
        AgentRuntimeError,
        AgentRuntimeDefect,
        CodexAppServerResponseError,
        OSError,
        TimeoutError,
    ):
        return []


async def describe(worker: Worker, entry: dict) -> dict:
    if not rich(entry):
        return {}
    choices = await models(worker)
    return {
        "richEdit": True,
        "model": entry.get("queue_model", ""),
        "models": choices,
        "attachments": entry.get("attachment_input", {}).get("attachments", []),
        "threadReferences": entry.get("thread_references", []),
    }


async def select_model(worker: Worker, action: str) -> bool:
    entry = worker.inputs.entries[action]
    if model := entry.get("queue_model"):

        def applied(receipt: str) -> None:
            entry["queue_model_receipt"] = receipt
            worker.inputs.save()

        try:
            await native_controls.require(worker.provider, native_controls.ModelSelection).select_queued_model(model, on_native_reply=applied)
        except UnsupportedCapability as error:
            worker._record(action, "refused", reason=error.reason)
            return False
        except (
            AgentRuntimeError,
            AgentRuntimeDefect,
            CodexAppServerResponseError,
            OSError,
            TimeoutError,
        ):
            worker._record(action, "refused", reason="model_selection_unconfirmed_before_send")
            return False
    return True


def retained_segments(entry: dict, text: str) -> tuple[list[dict], list[list[int]]]:
    """Locate the original non-text segments, in order, in an edited UTF-8 prompt.

    A forward and a backward pass must agree on every occurrence. This keeps
    equal quotes distinct and refuses a replacement, removal or ambiguous copy.
    """
    source = entry.get("queued_editor", {}).get("segments", entry.get("source_segments", []))
    offsets = entry["source_offsets"]
    chips = [segment for segment in source if "text" not in segment]
    if len(chips) != len(offsets) or not any("reviewComment" in chip for chip in chips):
        raise ValueError("missing frozen quote")
    old, new = entry["queue_text"].encode(), text.encode()
    edits: list[list[int]] = []
    chunks = []
    at = prior = 0
    for (start, end), chip in zip(offsets, chips, strict=True):
        if not prior <= start < end <= len(old):
            raise ValueError("invalid source span")
        prior = end
        chunk = old[start:end]
        found = new.find(chunk, at)
        if found < 0 or "citation" in chip and bool(start) != bool(found):
            raise ValueError("edited quote")
        at = found + len(chunk)
        chunks.append(chunk)
        edits.append([found, at])
    at = len(new)
    for (start, _), chunk in zip(reversed(edits), reversed(chunks), strict=True):
        if new.rfind(chunk, 0, at) != start:
            raise ValueError("ambiguous quote")
        at = start
    parts: list[dict] = []
    at = 0
    for (start, end), chip in zip(edits, chips, strict=True):
        if at < start:
            parts.append({"text": new[at:start].decode()})
        parts.append(chip)
        at = end
    if at < len(new):
        parts.append({"text": new[at:].decode()})
    return parts, edits


async def apply(worker: Worker, request: dict, entry: dict[str, Any]) -> bool:
    action, target, args = request["action_id"], request["target_id"], request.get("arguments", {})

    def fail(state: str, reason: str) -> bool:
        worker.inputs.settle(action, state, reason=reason)
        return False

    def waiting() -> bool:
        return (
            not worker.retiring
            and request["thread"] == worker.provider.thread_id
            and request["epoch"] == worker.editor.epoch
            and entry.get("state") == "queued"
            and not (entry.get("goal_clear") or entry.get("goal_control"))
            and (not worker.turn or worker.turn.get_name() != target)
            and args.get("base_sha256") == revision(entry)
        )

    if not waiting():
        return fail("refused", "queue_changed")
    allowed = {"text", "base_sha256"}
    if rich(entry):
        allowed.update(("attachments", "threadReferences", "model"))
    text = args.get("text")
    if args.keys() - allowed or not isinstance(text, str):
        return fail("invalid", "invalid_arguments")
    automatic = entry.get("automatic")
    offsets = entry.get("source_offsets")
    segments = None
    if offsets and text != entry["queue_text"]:
        try:
            segments, offsets = retained_segments(entry, text)
        except (KeyError, TypeError, ValueError):
            return fail("refused", "queue_quote_changed")
    elif not offsets and (not automatic or automatic == "worktree-continuation"):
        text = trim_prompt(text)
    old_stage = entry.get("attachment_input", {})
    files = args.get("attachments", old_stage.get("attachments", []))
    refs = args.get("threadReferences", entry.get("thread_references", []))
    model = args.get("model", entry.get("queue_model", ""))
    if (
        not isinstance(files, list)
        or not isinstance(refs, list)
        or not isinstance(model, str)
        or not (valid_brief(text, automatic) or files and not trim_prompt(text))
    ):
        return fail("invalid", "invalid_arguments")
    if (
        not files
        and not refs
        and not automatic
        and "output_schema" not in entry
        and (
            (compact_instructions(text) is not None) != ("compact_thread" in entry)
            or composer_command(text)[0] == "/goal"
        )
    ):
        return fail("refused", "queue_command_changed")
    if "model" in args and model and model not in await models(worker):
        return fail("refused", "model_unavailable")

    verified = request.get("verified_thread_references", []) if "threadReferences" in args else refs
    try:
        body = worker.conversation.resolve_references(text, refs, verified, target)
    except (KeyError, TypeError, ValueError):
        return fail("invalid", "thread_reference_unavailable")
    if "output_schema" in entry:
        body = workflow_prompt(body, entry["output_schema"])
    staged = None
    if files:
        if "attachments" in args:
            staged = {
                "scope": "note",
                "session_protocol": request["session_protocol"],
                "action_id": target,
                "upload_id": action,
                "thread": worker.conversation.public,
                "epoch": request["epoch"],
                "attachments": files,
                "brief": body,
            }
        else:
            staged = {**old_stage, "brief": body}
        try:
            types = worker._attachment_types().get("queue", ())
            if any(f["mediaType"] not in types for f in files):
                return fail("refused", "attachment_type_unavailable")
            if "attachments" in args and not attachment_sizes_fit(files):
                return fail("refused", "attachment_input_limit")
            prompt = await worker._load_attachments(staged)
            worker.provider.validate_input(prompt, "queue")
        except InvalidAgentRequest:
            return fail("refused", "attachment_input_limit")
        except (OSError, KeyError, TypeError, ValueError):
            return fail("invalid", "sealed_attachments_invalid")
    else:
        prompt = body
    if not waiting():
        return fail("refused", "queue_changed")
    if old_stage and "attachments" in args:
        owner = old_stage.get("upload_id", target)
        worker.inputs.entries[owner]["queue_upload_released"] = True
    if staged:
        entry["attachment_input"] = staged
        entry.pop("payload", None)
    else:
        entry.pop("attachment_input", None)
        entry["payload"] = body
    if text != entry["queue_text"]:
        entry["queue_text_changed"] = True
        if offsets:
            entry["source_offsets"] = offsets
        if segments is None:
            entry.pop("source_segments", None)
            segments = [{"text": text}] if text else []
        elif "source_segments" in entry:
            entry["source_segments"] = segments
        if draft := entry.get("queued_editor"):
            draft["segments"] = segments
    entry.update(
        queue_text=text,
        payload_sha256=composed_digest(prompt),
        queue_revision=request["digest"],
        thread_references=refs,
        queue_model=model,
    )
    return True
