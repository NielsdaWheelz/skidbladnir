"""An address index over a Claude session's canonical main chain."""

from __future__ import annotations

import json
import os
import re
from asyncio import CancelledError
from bisect import bisect_left
from collections import Counter, defaultdict
from collections.abc import Callable, Collection, Iterator
from datetime import datetime
from itertools import pairwise
from pathlib import Path
from threading import Lock
from types import SimpleNamespace
from typing import Any, BinaryIO
from xml.etree import ElementTree

from . import _published_html, _sent_message, _tool_images
from ._claude_guidance import retained_guidance
from ._idle_compaction import ClaudeContextSample, context_sample
from ._input_attachments import (
    ComposedInput,
    PartDigest,
    claude_input_digest,
    claude_steer_id,
    composed_digest,
    original_image_digest,
)
from ._input_history import InputBindings, TimedInput, native_input_text
from ._review_items import (
    ProposedPlan,
    block,
    display_json,
    review_timestamp,
    tool_content,
    visible_text,
)
from ._review_steps import ProviderRecord, activity, claude_step, typed_row
from ._workflow_output import CLAUDE_SENT_MESSAGE
from .errors import SessionMismatch


def workflow_member_id(run: str, index: int, attempt: object = 1) -> str:
    member = f"{run}/agent/{index}"
    return f"{member}/attempt/{attempt}" if type(attempt) is int and attempt > 1 else member


def saved_workspace(journal: Path, thread: str, initial: str | None) -> str | None:
    """The SDK's cwd comes from the journal head. Claude records moves separately."""
    cwd = initial
    with journal.open("rb") as stream:
        for line in stream:
            if b'"relocated"' not in line or b'"relocatedCwd"' not in line:
                continue
            try:
                row = json.loads(line)
            except (ValueError, UnicodeError):
                continue
            if (
                isinstance(row, dict)
                and row.get("type") == "relocated"
                and row.get("sessionId") == thread
            ):
                cwd = row.get("relocatedCwd")
    if isinstance(cwd, str) and Path(cwd).is_absolute():
        return cwd
    return None


def compaction_block(thread: str, ident: str) -> dict[str, Any]:
    return block(
        "claude", thread, ident, ident + "/status", "status", ident, "conversation compacted"
    )


def away_summary_block(
    thread: str, ident: str, content: str, *, archived: bool = False
) -> dict[str, Any]:
    return block(
        "claude",
        thread,
        ident,
        ident + "/recap",
        "status",
        ident if archived else None,
        f"※ recap: {content}",
    )


def command_block(thread: str, turn: str, ident: str, output: str) -> dict[str, Any]:
    text = output.removeprefix("<local-command-stdout>").removesuffix("</local-command-stdout>")
    return block("claude", thread, turn, ident + "/output", "command_result", None, text)


def _rejected_tool(row: dict[str, Any]) -> tuple[str, str] | None:
    origin = row.get("sourceToolAssistantUUID")
    message = row.get("message")
    parts = message.get("content") if isinstance(message, dict) else None
    if (
        row.get("type") == "user"
        and row.get("toolDenialKind") == "user-rejected"
        and row.get("toolDenialBeforeRun") is True
        and row.get("toolUseResult") == "User rejected tool use"
        and isinstance(origin, str)
        and row.get("parentUuid") == origin
        and isinstance(parts, list)
        and len(parts) == 1
        and isinstance(part := parts[0], dict)
        and part.get("type") == "tool_result"
        and part.get("is_error") is True
        and isinstance(tool := part.get("tool_use_id"), str)
        and tool
    ):
        return origin, tool
    return None


def _file_edit_call(parts: Any, tool: str) -> bool:
    return isinstance(parts, list) and any(
        isinstance(entry, dict)
        and entry.get("type") == "tool_use"
        and entry.get("id") == tool
        and entry.get("name") in ("Edit", "MultiEdit", "Write")
        for entry in parts
    )


def tool_call_ids(parts: Any, name: str) -> set[str]:
    if not isinstance(parts, list):
        return set()
    return {
        p["id"]
        for p in parts
        if isinstance(p, dict)
        and p.get("type") == "tool_use"
        and p.get("name") == name
        and isinstance(p.get("id"), str)
    }


def _tool_edge(row: dict[str, Any]) -> dict[str, Any]:
    """Index a native response shard, its tool result, or its Bash hook."""
    if row.get("teamName"):
        return {}
    if row["type"] == "attachment":
        hook = row.get("attachment")
        if (
            isinstance(hook, dict)
            and hook.get("type") == "hook_additional_context"
            and (event := hook.get("hookEvent")) in ("PostToolUse", "PostToolUseFailure")
            and hook.get("hookName") == f"{event}:Bash"
            and isinstance(tool := hook.get("toolUseID"), str)
            and tool
        ):
            return {"bash_hook": tool, "approval_guidance": retained_guidance(hook) is not None}
        return {}
    message = row.get("message")
    if row.get("isMeta") or not isinstance(message, dict):
        return {}
    parts = message.get("content")
    if not isinstance(parts, list):
        return {}
    if row["type"] == "assistant" and isinstance(message_id := message.get("id"), str):
        calls = [
            (part["id"], part.get("name"))
            for part in parts
            if isinstance(part, dict)
            and part.get("type") == "tool_use"
            and isinstance(part.get("id"), str)
            and part["id"]
        ]
        if message_id and calls:
            return {
                "parallel_call": (message_id, tuple(tool for tool, _ in calls)),
                "sent_calls": tool_call_ids(parts, CLAUDE_SENT_MESSAGE),
                "write_calls": tuple(tool for tool, name in calls if name == "Write"),
                "bash_tools": tuple(tool for tool, name in calls if name == "Bash"),
            }
    if (
        row["type"] == "user"
        and isinstance(source := row.get("sourceToolAssistantUUID"), str)
        and source == row.get("parentUuid")
    ):
        edge = {}
        if len(parts) == 1 and isinstance(part := parts[0], dict) and (
            part.get("type") == "tool_result" and isinstance(tool := part.get("tool_use_id"), str)
        ):
            edge["parallel_result"] = (source, tool)
        if outputs := tool_outputs(parts, row.get("toolUseResult")):
            edge["figure_results"] = [(source, call) for call in outputs]
        return edge
    return {}


def _parallel_rows(rows: list[dict[str, Any]], chain: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Expand a retained response whose result ancestry passes through one tool shard."""
    primary = {row["uuid"]: row for row in chain}
    anchors: dict[str, int] = {}
    for row in chain:
        if (
            (edge := row.get("parallel_result"))
            and (call := primary.get(edge[0])) is not None
            and (response := call.get("parallel_call"))
            and edge[1] in response[1]
            and call["offset"] < row["offset"]
        ):
            anchors[response[0]] = row["offset"]
    if not anchors or any(left["offset"] >= right["offset"] for left, right in pairwise(chain)):
        return chain

    groups: dict[str, list[dict[str, Any]]] = defaultdict(list)
    for row in rows:
        if (call := row.get("parallel_call")) and row["offset"] < anchors.get(call[0], -1):
            groups[call[0]].append(row)
    if not any(
        len(group) > 1 or len(group[0]["parallel_call"][1]) > 1 for group in groups.values()
    ):
        return chain
    counts = Counter(row["uuid"] for row in rows)
    calls = {}
    for group, members in groups.items():
        tools = [tool for row in members for tool in row["parallel_call"][1]]
        if (
            len(tools) < 2
            or len(set(tools)) != len(tools)
            or members[0]["uuid"] not in primary
            or any(counts[row["uuid"]] != 1 for row in members)
        ):
            continue
        # Native writes consecutive shards of one response as a parent ladder.
        # A shard outside that ladder cannot be inferred from the message id alone.
        if any(
            right["uuid"] not in primary and right["parentUuid"] != left["uuid"]
            for left, right in pairwise(members)
        ):
            continue
        calls.update((row["uuid"], (row, anchors[group])) for row in members)

    results: dict[tuple[str, str], dict[str, Any] | None] = {}
    for row in rows:
        if (
            (edge := row.get("parallel_result"))
            and (source := calls.get(edge[0])) is not None
            and source[0]["offset"] < row["offset"] <= chain[-1]["offset"]
            and edge[1] in source[0]["parallel_call"][1]
            and counts[row["uuid"]] == 1
        ):
            results[edge] = None if edge in results else row

    # The retained assistant response issued every shard on its verified ladder,
    # including a call whose result never arrived before the writer exited.
    extra = {key: call for key, (call, _) in calls.items() if key not in primary}
    branch_hooks: dict[str, tuple[str, int]] = {}
    for (source_id, tool), row in results.items():
        source, anchor = calls[source_id]
        if row is None or row["uuid"] in primary or row["offset"] > anchor:
            continue
        extra[row["uuid"]] = row
        if tool in source["bash_tools"]:
            branch_hooks[row["uuid"]] = tool, row["offset"]
    if branch_hooks:
        children = Counter(row["parentUuid"] for row in rows)
        for row in rows:
            parent = row["parentUuid"]
            if (
                (branch := branch_hooks.get(parent)) is None
                or row.get("bash_hook") != branch[0]
                or children[parent] != 1
                or counts[row["uuid"]] != 1
                or not branch[1] < row["offset"] <= chain[-1]["offset"]
            ):
                continue
            # Project hooks can precede the submitted note. They establish the
            # native path but their private model context stays out of review.
            branch_hooks[row["uuid"]] = branch[0], row["offset"]
            if row.get("approval_guidance") and row["uuid"] not in primary:
                extra[row["uuid"]] = row
    return sorted([*chain, *extra.values()], key=lambda row: row["offset"]) if extra else chain


def proposed_plan(value: object) -> str | None:
    if isinstance(value, dict) and value.get("type") == "record":
        value = value.get("value")
    plan = value.get("plan") if isinstance(value, dict) else None
    if isinstance(plan, str):
        return plan if plan.strip() else None
    return None


def tool_outputs(parts: object, structured: object = None) -> dict[str, object]:
    """Index returned attachment ids and image content by the native tool-use id."""
    if not isinstance(parts, list):
        return {}
    results = [p for p in parts if isinstance(p, dict) and p.get("type") == "tool_result"]
    outputs = {}
    for p in results:
        call = p.get("tool_use_id")
        if not isinstance(call, str):
            continue
        if len(results) == 1 and _tool_images.has_image(structured):
            outputs[call] = structured
        elif _tool_images.has_image(p.get("content")):
            outputs[call] = p["content"]
        elif not p.get("is_error") and (attachment := _published_html.returned_attachment(p.get("content"))):
            outputs[call] = attachment
    return outputs


def tool_figure(row: dict, name: object, call: str, output: object) -> dict | None:
    if name == "mcp__skid_workflow__html_render":
        if isinstance(output, str):
            return _published_html.PublishedCall(row, call, output)
    elif media := _tool_images.images(output):
        return _tool_images.ToolImages(row, media)
    return None


def content_blocks(
    thread: str,
    turn: str,
    item: str,
    role: str,
    content: Any,
    cutoff: str = "",
    *,
    tool_result: Any = None,
    sent_calls: set[str] | None = None,
    write_calls: Collection[str] = (),
    declined: bool = False,
    outputs: dict[str, object] | None = None,
    timestamp: object = None,
    observed: bool = False,
) -> list[dict[str, Any]]:
    """Use the same provider row and content indices in the journal and live reader."""
    parts = content if isinstance(content, list) else [{"type": "text", "text": content}]
    result = []
    for i, part in enumerate(parts):
        part = part if isinstance(part, dict) else {}
        kind = part.get("type")
        if not isinstance(kind, str):
            kind = "untyped content"
        display_only = False
        if kind == "text":
            text, kind = part.get("text"), role
        elif kind == "tool_result" or kind.endswith("_tool_result"):
            if sent_calls and part.get("tool_use_id") in sent_calls and not part.get("is_error"):
                published = _sent_message.published_block(
                    "claude", thread, turn, f"{item}/{i}", item, part.get("content")
                )
                if published is not None:
                    result.append(typed_row(published, "step", {"verb": "call", "object": "published reply"}, actor="agent", timestamp=timestamp))
                    continue
            display_only = kind != "tool_result"
            text = tool_content(part.get("content")) or kind.replace("_", " ")
            if part.get("is_error"):
                text = f"error\n{text}"
        elif kind in ("tool_use", "server_tool_use"):
            display_only = part.get("name") == CLAUDE_SENT_MESSAGE
            text = f"{part.get('name') or 'unnamed tool'}\n{display_json(part.get('input'))}"
        elif kind == "thinking":
            text = part.get("thinking")
        elif kind == "redacted_thinking":
            text = "[reasoning withheld by claude]"
        elif kind in ("image", "document", "audio"):
            title = part.get("title")
            text = f"[{kind}: {title}]" if isinstance(title, str) and title else f"[{kind}]"
        else:
            text, display_only = kind, True
        if isinstance(text, str):
            row = block("claude", thread, turn, f"{item}/{i}", kind, cutoff, text)
            if kind == "tool_use" and outputs and isinstance(call := part.get("id"), str):
                if call in outputs:
                    row = tool_figure(row, part.get("name"), call, outputs[call]) or row
            if kind == "assistant":
                from . import _reply_figures
                from ._shell_blocks import commands

                row = _reply_figures.assistant(row, text)
                if lines := commands(text):
                    row["shellLines"] = lines
            if kind in ("user", "assistant"):
                result.append(typed_row(row, "prompt" if kind == "user" else "reply", {},
                                        actor="author" if kind == "user" else "agent",
                                        timestamp=timestamp, observed=observed))
            else:
                facts = claude_step(part, row["id"], row["visibleText"], archived=bool(cutoff),
                                    result=tool_result if len(parts) == 1 else None)
                result.append(typed_row(row, "step", facts, actor="agent", timestamp=timestamp,
                                        observed=observed, display_only=display_only))
        if kind == "tool_use" and part.get("name") == "ExitPlanMode":
            if plan := proposed_plan(part.get("input")):
                result.append(
                    typed_row(ProposedPlan(
                        block("claude", thread, turn, f"{item}/plan-{i}", "proposed_plan", cutoff, plan),
                        plan,
                    ), "step", {"verb": "plan", "object": "proposed plan"}, actor="agent",
                              timestamp=timestamp, observed=observed)
                )
    tool_ids = [p.get("tool_use_id") for p in parts if isinstance(p, dict) and p.get("type") == "tool_result"]
    if declined:
        row = block("claude", thread, turn, f"{item}/diff", "file_change", cutoff, "File edit declined")
        result.append(typed_row(row, "step", {"id": tool_ids[0] if len(tool_ids) == 1 else row["id"],
                                               "verb": "edit", "state": "declined"},
                                actor="agent", timestamp=timestamp, observed=observed))
    elif (
        isinstance(tool_result, dict)
        and isinstance(path := tool_result.get("filePath"), str)
        and len(tool_ids) == 1
        and not any(isinstance(p, dict) and p.get("is_error") is True for p in parts)
    ):
        patch = tool_result.get("structuredPatch")
        created = (
            role == "user"
            and isinstance(tool_ids[0], str)
            and tool_ids[0] in write_calls
            and os.path.isabs(path)
            and tool_result.get("type") == "create"
            and patch == []
            and "originalFile" in tool_result
            and tool_result["originalFile"] is None
            and tool_result.get("userModified") is False
            and isinstance(tool_result.get("content"), str)
        )
        if created:
            # Claude Write returns the complete new file instead of a unified hunk.
            body = tool_result["content"]
            added = body.count("\n") + int(bool(body) and not body.endswith("\n"))
            removed = 0
        elif isinstance(patch, list) and patch:
            lines = []
            added = removed = 0
            for hunk in patch:
                spans = ("oldStart", "oldLines", "newStart", "newLines")
                if (
                    not isinstance(hunk, dict)
                    or not all(type(hunk.get(k)) is int for k in spans)
                    or not isinstance(hunk.get("lines"), list)
                    or not all(isinstance(line, str) for line in hunk["lines"])
                ):
                    return result
                lines.append(
                    f"@@ -{hunk['oldStart']},{hunk['oldLines']} +{hunk['newStart']},{hunk['newLines']} @@"
                )
                lines.extend(hunk["lines"])
                added += sum(line.startswith("+") for line in hunk["lines"])
                removed += sum(line.startswith("-") for line in hunk["lines"])
            body = "\n".join(lines)
        else:
            return result
        text = path + "\n" + (body or "Created empty file")
        row = block("claude", thread, turn, f"{item}/diff", "file_change", cutoff, text)
        row["editFiles"] = [path]
        head = visible_text(path) + "\n"
        span = {"startByte": len(head.encode()), "endByte": len(row["visibleText"].encode())}
        if os.path.isabs(path) and body and row["visibleText"].startswith(head) and span["endByte"] > span["startByte"]:
            row["codeFiles"] = [{**span, "path": path, **({"plainSide": "new"} if created else {})}]
        result.append(typed_row(row, "step", {"id": tool_ids[0] or row["id"], "verb": "edit", "object": path,
                                               "body": span, "diff": span, "added": added, "removed": removed},
                                actor="agent", timestamp=timestamp, observed=observed))
    return result


def child_items(
    thread: str,
    child: str,
    work: str,
    messages: list[Any],
    tool_results: dict[str, tuple[Any, bool]] | None = None,
) -> dict[str, list[dict[str, Any]]]:
    """Preserve each subagent's native namespace and independently sealed replies."""
    result: dict[str, list[dict[str, Any]]] = {}
    cutoff = ""
    sent_calls, write_calls = set(), set()
    for msg in messages:
        if msg.type == "assistant":
            parts = msg.message.get("content")
            sent_calls.update(tool_call_ids(parts, CLAUDE_SENT_MESSAGE))
            write_calls.update(tool_call_ids(parts, "Write"))
    outputs = {}
    for msg in messages:
        if msg.type == "user":
            structured, _ = (tool_results or {}).get(msg.uuid, (None, False))
            outputs.update(tool_outputs(msg.message.get("content"), structured))
    for msg in reversed(messages):
        if msg.session_id != thread or not msg.uuid:
            raise SessionMismatch("The native Claude child changed conversations")
        if msg.type == "assistant" and msg.message.get("stop_reason") in (
            "end_turn",
            "stop_sequence",
        ):
            cutoff = msg.uuid
        native_result, declined = (tool_results or {}).get(msg.uuid, (None, False))
        rows = content_blocks(
            thread,
            child,
            f"agent:{child}/{msg.uuid}",
            msg.type,
            msg.message.get("content"),
            cutoff,
            tool_result=native_result,
            sent_calls=sent_calls,
            write_calls=write_calls,
            declined=declined,
            outputs=outputs,
        )
        for row in rows:
            row["workId"] = work
        result[msg.uuid] = rows
    return dict(reversed(result.items()))


def _bind_manual_compactions(rows: list[dict[str, Any]]) -> dict[str, str]:
    """Use Claude's parent UUIDs and shared prompt id to bind a completed local command."""
    by_id = {
        row["uuid"]: row
        for row in rows
        if row["local"] and not row["isSidechain"] and not row["teamName"]
    }
    result = {}
    for output in by_id.values():
        if not (prompt := output.get("compact_output")):
            continue
        command = by_id.get(output["parentUuid"], {})
        if command.get("compact_command") != prompt:
            continue
        prior = by_id.get(command["parentUuid"], {})
        if prior.get("harness_prompt") == prompt:
            prior = by_id.get(prior["parentUuid"], {})
        if prior.get("compact_summary") != prompt:
            continue
        boundary = by_id.get(prior["parentUuid"], {})
        if boundary.get("manual_boundary"):
            result[command["uuid"]] = boundary["uuid"]
            output["compact_echo"] = command["uuid"]
    return result


class ClaudeHistory:
    """Keep native row addresses in memory and read visible bytes from their source."""

    def __init__(
        self,
        thread: str,
        cwd: Path,
        locate: Callable[[str, str], Path | None],
        chain: Callable[[list[dict[str, Any]]], list[dict[str, Any]]],
        child_chain: Callable[[list[dict[str, Any]]], list[dict[str, Any]]],
    ) -> None:
        self.thread = thread
        self.cwd = cwd
        self.locate = locate
        self.chain = chain
        self.child_chain = child_chain
        self.lock = Lock()
        self.rows: list[dict[str, Any]] = []
        self.visible: list[dict[str, Any]] = []
        self.positions: dict[str, int] = {}
        self.review_rows = self.visible
        self.review_positions = self.positions
        self.figure_results: dict[tuple[str, str], dict[str, Any]] = {}
        self.finished: dict[str, list[int]] = {}
        self.goal: dict[str, Any] | None = None
        self.custom_title = self.ai_title = ""
        self.command_effects: dict[str, dict[str, Any]] = {}
        self.compact_receipts: dict[str, str] = {}
        self.last_cut: tuple[int, str] | None = None
        self.removed: set[str] = set()
        self.identity: tuple[int, int] | None = None
        self.end = 0
        self.mtime = 0

    def _refresh(self, stream: BinaryIO, cancelled: Callable[[], bool] | None = None) -> None:
        stat = os.fstat(stream.fileno())
        identity = stat.st_dev, stat.st_ino
        if (
            identity != self.identity
            or stat.st_size < self.end
            or (stat.st_size == self.end and stat.st_mtime_ns != self.mtime)
        ):
            self.rows.clear()
            self.visible.clear()
            self.positions.clear()
            self.review_rows = self.visible
            self.review_positions = self.positions
            self.figure_results.clear()
            self.finished.clear()
            self.goal = None
            self.custom_title = self.ai_title = ""
            self.command_effects.clear()
            self.compact_receipts.clear()
            self.last_cut = None
            self.removed.clear()
            self.end = 0
        self.identity, self.mtime = identity, stat.st_mtime_ns
        added = []
        end = self.end
        stream.seek(end)
        while end < stat.st_size:
            if cancelled and cancelled():
                raise CancelledError
            offset = end
            line = stream.readline(stat.st_size - offset)
            if not line.endswith(b"\n"):
                break  # The provider is still appending this record.
            end += len(line)
            row = json.loads(line)
            if not isinstance(row, dict):
                raise SessionMismatch("Claude returned an invalid native record")
            kind = row.get("type")
            if row.get("sessionId") == self.thread and not row.get("isSidechain"):
                if kind == "custom-title" and isinstance(title := row.get("customTitle"), str):
                    self.custom_title = title
                elif kind == "ai-title" and isinstance(title := row.get("aiTitle"), str):
                    self.ai_title = title
            if (
                kind == "last-prompt"
                and row.get("sessionId") == self.thread
                and row.get("explicit") is True
                and row.get("rewound") is True
            ):
                if not isinstance(row.get("cutUuid"), str) or "leafUuid" not in row:
                    raise SessionMismatch("Claude wrote an incomplete rewind checkpoint")
                added.append({"cut": row["cutUuid"], "leaf": row["leafUuid"], "offset": offset})
                continue
            if kind not in (
                "user",
                "assistant",
                "attachment",
                "system",
                "progress",
            ) or not isinstance(row.get("uuid"), str):
                continue
            steer = None
            attachment = row.get("attachment")
            if (
                kind == "attachment"
                and isinstance(attachment, dict)
                and attachment.get("type") == "queued_command"
                and attachment.get("commandMode") == "prompt"
                and attachment.get("rowSource") == "local"
                and attachment.get("hostsOwnTurn") is True
                and isinstance(attachment.get("prompt"), (str, list))
                and isinstance(attachment.get("source_uuid"), str)
            ):
                kind, steer = "user", attachment["source_uuid"]
            content = (row.get("message") or {}).get("content")
            extra = (
                _tool_edge(row)
                if row.get("sessionId") == self.thread and not row.get("isSidechain")
                else {}
            )
            if kind == "user" and isinstance(prompt := row.get("promptId"), str) and prompt:
                if row.get("rowSource") == "harness" and row.get("isMeta") is True:
                    extra["harness_prompt"] = prompt
                elif row.get("rowSource") == "local":
                    if row.get("isCompactSummary") is True:
                        extra["compact_summary"] = prompt
                    elif isinstance(content, str):
                        if "<command-name>/compact</command-name>" in content.split("\n", 2)[:2]:
                            extra["compact_command"] = prompt
                        elif (
                            content.startswith("<local-command-stdout>")
                            and content.endswith("</local-command-stdout>")
                            and content.removeprefix("<local-command-stdout>")
                            .removesuffix("</local-command-stdout>")
                            .strip()
                            == "Compacted"
                        ):
                            extra["compact_output"] = prompt
            if (
                kind == "assistant"
                and isinstance(content, list)
                and any(
                    isinstance(part, dict)
                    and part.get("type") == "tool_use"
                    and part.get("name") in ("Agent", "Task", "Workflow")
                    for part in content
                )
                or kind == "user"
                and isinstance(row.get("toolUseResult"), dict)
                and (
                    row["toolUseResult"].get("workflowName") or row["toolUseResult"].get("agentId")
                )
            ):
                extra["agent_tool"] = True
            if (
                kind == "system"
                and row.get("subtype") == "compact_boundary"
                and row.get("content") == "Conversation compacted"
            ):
                extra["compaction"] = True
                metadata = row.get("compactMetadata")
                if isinstance(metadata, dict):
                    extra["manual_boundary"] = metadata.get("trigger") == "manual"
                    extra["preservation"] = (
                        row.get("logicalParentUuid"),
                        metadata.get("preservedSegment"),
                        metadata.get("preservedMessages"),
                    )
            elif (
                kind == "attachment"
                and isinstance(attachment, dict)
                and attachment.get("type") == "goal_status"
            ):
                extra["goal"] = attachment
            elif (
                kind == "system"
                and row.get("subtype") == "informational"
                and row.get("level") == "warning"
                and row.get("isMeta") is False
                and isinstance(warning := row.get("content"), str)
                and warning.startswith("Goal cleared after an unrecoverable error (")
                and warning.endswith("Run /goal again to continue.")
            ):
                extra["goal_warning"] = True
            elif kind == "system" and row.get("subtype") == "away_summary":
                extra["away_summary"] = (
                    row.get("isMeta") is False
                    and isinstance(summary := row.get("content"), str)
                    and bool(summary.strip())
                )
            elif (
                kind == "system"
                and row.get("subtype") == "local_command"
                and isinstance(row.get("commandRun"), dict)
            ):
                extra["command"] = row["commandRun"]
            elif kind == "user" and row.get("turnCompanion") is True and row.get("isMeta") is True:
                if isinstance(content, list) and any(
                    isinstance(part, dict)
                    and part.get("type") == "text"
                    and isinstance(part.get("text"), str)
                    and part["text"].startswith("Base directory for this skill: ")
                    for part in content
                ):
                    extra["skill"] = True
            starts = (
                kind == "user"
                and not steer
                and (
                    isinstance(content, str)
                    or isinstance(content, list)
                    and any(
                        isinstance(part, dict) and part.get("type") != "tool_result"
                        for part in content
                    )
                )
            )
            added.append(
                {
                    "uuid": row["uuid"],
                    "parentUuid": row.get("parentUuid"),
                    "isMeta": bool(row.get("isMeta")),
                    "isSidechain": bool(row.get("isSidechain")),
                    "teamName": bool(row.get("teamName")),
                    "length": len(line),
                    "type": kind,
                    "offset": offset,
                    "starts": starts,
                    "timestamp": row.get("timestamp"),
                    "error": row.get("isApiErrorMessage") is True,
                    "finished": kind == "assistant"
                    and (row.get("message") or {}).get("stop_reason")
                    in ("end_turn", "stop_sequence"),
                    "steer": steer,
                    "origin": row.get("origin") if starts else None,
                    "local": row.get("sessionId") == self.thread,
                    **extra,
                }
            )
        if not added:
            self.end = end
            return
        rows = list(self.rows)
        last_cut = self.last_cut
        removed = set(self.removed)
        for addr in added:
            if "cut" not in addr:
                if addr.get("goal_warning") and not any(
                    parent["uuid"] == addr["parentUuid"]
                    and parent["local"]
                    and not (parent["isSidechain"] or parent["teamName"])
                    and (goal := parent.get("goal"))
                    and goal.get("sentinel") is True
                    and goal.get("met") is True
                    for parent in reversed(rows)
                ):
                    del addr["goal_warning"]
                rows.append(addr)
                continue
            chain = self.chain(rows)
            positions = {row["uuid"]: i for i, row in enumerate(chain)}
            target, leaf = addr["cut"], addr["leaf"]
            if target not in positions or (leaf is not None and leaf not in positions):
                raise SessionMismatch("The Claude rewind checkpoint has no reachable ancestry")
            keep = 0 if leaf is None else positions[leaf] + 1
            if positions[target] < keep:
                raise SessionMismatch("Claude retained the requested rewind target")
            kept = _parallel_rows(rows, chain[:keep])
            kept_ids = {row["uuid"] for row in kept}
            cut = {r["uuid"] for r in _parallel_rows(rows, chain) if r["uuid"] not in kept_ids}
            last_cut = (addr["offset"], target)
            removed.update(cut)
            prefix, _ = self._compacted_prefix(rows, kept)
            kept_ids = {row["uuid"] for row in (*prefix, *kept)}
            removed.update(
                row["uuid"]
                for row in rows
                if row.get("away_summary") and row["local"] and row["uuid"] not in kept_ids
            )
            rows = prefix + kept
        self.rows, self.end, self.last_cut = rows, end, last_cut
        self.removed = removed
        if any(row.get("compact_output") or "cut" in row for row in added):
            self.compact_receipts = _bind_manual_compactions(rows)
        self.visible.clear()
        self.positions.clear()
        self.finished.clear()
        self.command_effects.clear()
        self.goal = None
        root = ""
        chain = _parallel_rows(self.rows, self.chain(self.rows))
        # The SDK stops at the last user/assistant message. A local command can
        # finish with provider-owned output and no later conversational message.
        # An away summary can likewise be the most recent displayable row.
        # Extend only along its unique, directly linked native result.
        if chain:
            children: dict[str, list[dict[str, Any]]] = {}
            for row in self.rows:
                if (
                    row["local"]
                    and not (row["isSidechain"] or row["teamName"])
                    and row.get("away_summary") is not False
                ):
                    children.setdefault(row["parentUuid"], []).append(row)
            while len(tail := children.get(chain[-1]["uuid"], [])) == 1:
                child = tail[0]
                if (
                    not (
                        child.get("goal")
                        or child.get("command")
                        or child.get("skill")
                        or child.get("away_summary")
                        or child.get("approval_guidance")
                        or child.get("goal_warning")
                    )
                    or child["offset"] <= chain[-1]["offset"]
                ):
                    break
                chain.append(child)
        review = []
        for addr in chain:
            if not addr["local"] or addr["isSidechain"] or addr["teamName"]:
                continue
            if (
                addr["uuid"] in self.compact_receipts
                or addr.get("compact_echo") in self.compact_receipts
            ):
                continue
            if addr.get("away_summary"):
                review.append(addr)
                continue
            if goal := addr.get("goal"):
                condition = goal.get("condition")
                if not isinstance(condition, str) or not condition:
                    continue
                if goal.get("sentinel") and goal.get("met") is True:
                    self.goal = None
                    continue
                state = (
                    "failed" if goal.get("failed") else "completed" if goal.get("met") else "active"
                )
                prior = self.goal
                occurrence = (
                    prior["id"]
                    if prior and prior["label"] == condition and not goal.get("sentinel")
                    else addr["uuid"]
                )
                self.goal = {"id": occurrence, "kind": "goal", "state": state, "label": condition}
                if goal.get("sentinel"):
                    continue
            elif addr.get("command") or addr.get("skill"):
                self.command_effects[addr["parentUuid"]] = addr
                if addr.get("skill"):
                    continue
            elif not (addr.get("approval_guidance") or addr.get("goal_warning")) and (
                not addr.get("compaction")
                and addr["type"] not in ("user", "assistant")
                or addr["isMeta"]
            ):
                if addr["type"] in ("system", "progress", "attachment"):
                    review.append({**addr, "turn": root or addr["uuid"]})
                continue
            if addr["starts"]:
                root = addr["uuid"]
            addr["turn"] = root or addr["uuid"]
            if addr["finished"]:
                self.finished.setdefault(addr["turn"], []).append(len(self.visible))
            self.positions[addr["uuid"]] = len(self.visible)
            self.visible.append(addr)
            review.append(addr)
        prefix, preserved = self._compacted_prefix(self.rows, chain)
        if preserved:
            historical = []
            turn = ""
            for addr in prefix:
                if (
                    addr["uuid"] in self.compact_receipts
                    or addr.get("compact_echo") in self.compact_receipts
                ):
                    continue
                if addr.get("away_summary"):
                    historical.append((addr, ""))
                    continue
                if not (addr.get("approval_guidance") or addr.get("goal_warning")) and (
                    addr["isMeta"] or addr["type"] not in ("user", "assistant")
                ):
                    continue
                if addr["starts"]:
                    turn = addr["uuid"]
                if turn:
                    historical.append((addr, turn))
            restored = []
            endings = {}
            replies = Counter(turn for addr, turn in historical if addr["finished"])
            for addr, turn in reversed(historical):
                if addr.get("away_summary"):
                    if addr["uuid"] in preserved:
                        restored.append(addr)
                    continue
                if addr["finished"]:
                    endings[turn] = addr["uuid"]
                if addr["uuid"] in preserved and turn in endings:
                    restored.append(
                        {
                            **addr,
                            "turn": turn,
                            "review_cutoff": endings[turn],
                            "review_finishes_turn": addr["finished"] and replies[turn] == 1,
                        }
                    )
            review = [*reversed(restored), *review]
        self.review_rows = review
        self.review_positions = {row["uuid"]: index for index, row in enumerate(review)}
        self.figure_results = {
            edge: addr for addr in review for edge in addr.get("figure_results", ())
        }

    @staticmethod
    def _compacted_prefix(
        rows: list[dict[str, Any]], chain: list[dict[str, Any]]
    ) -> tuple[list[dict[str, Any]], set[str]]:
        """Resolve Claude's visible preserved segment through its actual old branch."""
        if not chain or not (preservation := chain[0].get("preservation")):
            return [], set()
        boundary = chain[0]
        logical, segment, messages = preservation
        if not (
            boundary["local"]
            and not (boundary["isMeta"] or boundary["isSidechain"] or boundary["teamName"])
            and boundary["parentUuid"] is None
            and isinstance(logical, str)
            and isinstance(segment, dict)
            and isinstance(messages, dict)
        ):
            return [], set()
        head, tail, anchor = (segment.get(key) for key in ("headUuid", "tailUuid", "anchorUuid"))
        listed, all_listed = messages.get("uuids"), messages.get("allUuids")
        if not (
            isinstance(head, str)
            and isinstance(tail, str)
            and isinstance(anchor, str)
            and anchor == messages.get("anchorUuid")
            and isinstance(listed, list)
            and listed
            and isinstance(all_listed, list)
            and all(isinstance(value, str) for value in listed)
            and all(isinstance(value, str) for value in all_listed)
        ):
            return [], set()
        selected = set(listed)
        if len(selected) != len(listed) or not selected <= set(all_listed):
            return [], set()
        by_id: dict[str, dict[str, Any] | None] = {}
        for addr in rows:
            key = addr["uuid"]
            by_id[key] = None if key in by_id else addr
        anchor_row = by_id.get(anchor)
        if not (
            anchor_row is not None
            and anchor_row["local"]
            and not (anchor_row["isSidechain"] or anchor_row["teamName"])
            and anchor_row["offset"] > boundary["offset"]
            and anchor_row in chain
        ):
            return [], set()
        prefix = []
        before = boundary["offset"]
        while isinstance(logical, str) and logical:
            prior = by_id.get(logical)
            if (
                prior is None
                or not prior["local"]
                or prior["isSidechain"]
                or prior["teamName"]
                or prior["offset"] >= before
            ):
                return [], set()
            prefix.append(prior)
            before, logical = prior["offset"], prior["parentUuid"]
        if logical is not None:
            return [], set()
        prefix.reverse()
        prefix = _parallel_rows(rows, prefix)
        positions = {row["uuid"]: index for index, row in enumerate(prefix)}
        if head not in positions or tail not in positions or positions[head] > positions[tail]:
            return [], set()
        segment_ids = {row["uuid"] for row in prefix[positions[head] : positions[tail] + 1]}
        return (prefix, selected) if selected <= segment_ids else ([], set())

    def compact_boundary(self, action: str) -> str | None:
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            return self.compact_receipts.get(action)

    def command_state(
        self, action: str = "", *, diagnostic: str | None = None
    ) -> tuple[dict[str, Any] | None, dict[str, Any]]:
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None, {}
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            goal = self.goal.copy() if self.goal else None
            if diagnostic:
                return goal, self._diagnostic_start(stream, action, diagnostic)
            occurrence = self.command_effects.get(action)
            if not occurrence:
                return goal, {}
            stream.seek(occurrence["offset"])
            row = json.loads(stream.readline())
            if (
                row.get("parentUuid") != action
                or row.get("sessionId") != self.thread
                or row.get("uuid") != occurrence["uuid"]
            ):
                raise SessionMismatch("Claude's command result changed")
            return goal, row

    def goal_after_turn(
        self, error_item: str
    ) -> tuple[dict[str, Any] | None, dict[str, Any] | None]:
        """Return the retained goal and any native warning caused by this exact error."""
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None, None
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            goal = self.goal.copy() if self.goal else None
            if error_item:
                cleared = {
                    row["uuid"]
                    for row in self.rows
                    if row["parentUuid"] == error_item and row.get("goal")
                }
                for row in reversed(self.review_rows):
                    if row.get("goal_warning") and row["parentUuid"] in cleared:
                        return goal, self._blocks(stream, row)[0]
            return goal, None

    def _diagnostic_start(self, stream: BinaryIO, action: str, name: str) -> dict[str, Any]:
        position = self.positions.get(action)
        if position is None:
            return {}
        parent = self.visible[position]
        stream.seek(parent["offset"])
        root = json.loads(stream.readline())
        text = (root.get("message") or {}).get("content")
        if (
            root.get("uuid") != action
            or root.get("sessionId") != self.thread
            or root.get("type") != "user"
            or not isinstance(prompt := root.get("promptId"), str)
            or not prompt
            or not isinstance(text, str)
            or f"<command-name>/{name}</command-name>" not in text.split("\n", 2)[:2]
        ):
            return {}
        for addr in reversed(self.rows):
            if addr["offset"] <= parent["offset"]:
                break
            if (
                addr["parentUuid"] != action
                or addr["type"] != "user"
                or not addr["local"]
                or not addr["isMeta"]
                or addr["isSidechain"]
                or addr["teamName"]
            ):
                continue
            stream.seek(addr["offset"])
            child = json.loads(stream.readline())
            if (
                child.get("turnCompanion") is True
                and child.get("promptId") == prompt
                and child.get("parentUuid") == action
                and child.get("sessionId") == self.thread
                and child.get("uuid") == addr["uuid"]
            ):
                content = (child.get("message") or {}).get("content")
                if not isinstance(content, list) or len(content) != 1:
                    continue
                part = content[0]
                if not (
                    isinstance(part, dict)
                    and part.get("type") == "text"
                    and isinstance(expansion := part.get("text"), str)
                ):
                    continue
                line = expansion.partition("\n")[0]
                if name == "debug" and line == "# Debug Skill":
                    return child
                if name != "doctor":
                    continue
                if line == "# Claude Code Doctor":
                    return child
                # The pinned doctor delegates prompt-audit to the bundled claude-api skill.
                directory = line.removeprefix("Base directory for this skill: ")
                if (
                    directory != line
                    and Path(directory).parts[-4:-2] == ("bundled-skills", "2.1.334")
                    and Path(directory).name == "claude-api"
                ):
                    return child
                if line.startswith(
                    "I ran `/doctor prompt-audit`, which hands off to the bundled claude-api skill"
                ):
                    return child
        return {}

    def rewind_base(self, target: str) -> tuple[str, int] | None:
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            users = [
                row["uuid"]
                for row in self.visible
                if row["starts"] and (row["origin"] or {}).get("kind") in (None, "human")
            ]
            return (users[-1], self.end) if target in users else None

    def rewind_checkpoint(self, target: str, previous_end: int) -> set[str] | None:
        """Read the flushed branch after an exact live control acknowledgement."""
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            if self.last_cut and self.last_cut[0] >= previous_end and self.last_cut[1] == target:
                return set(self.removed)
            return None

    def rewind_removed(self) -> set[str]:
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            raise SessionMismatch("The requested Claude conversation has no journal")
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            return set(self.removed)

    def retained_work(
        self, *, child_journals: dict[str, Path] | None = None
    ) -> tuple[dict[str, str], list[dict[str, Any]], bool]:
        """Bind native archives and child journals to retained calls on the canonical branch."""
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return {}, [], False
        direct: set[str] = set()
        workflows: dict[tuple[str, str, str], str] = {}
        notifications: dict[tuple[str, str], set[str]] = {}
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            for name, tool, receipt, _ in self._tool_receipts(stream, archive=True):
                if name in ("Agent", "Task"):
                    child = receipt.get("agentId")
                    if isinstance(child, str) and re.fullmatch(r"[\w-]{1,128}", child, re.ASCII):
                        direct.add(child)
                else:
                    checkpoint, task, workflow = (
                        receipt.get("runId"),
                        receipt.get("taskId"),
                        receipt.get("workflowName"),
                    )
                    if (
                        isinstance(checkpoint, str)
                        and re.fullmatch(r"wf_[\w-]{1,128}", checkpoint, re.ASCII)
                        and isinstance(task, str)
                        and re.fullmatch(r"[\w-]{1,128}", task, re.ASCII)
                        and isinstance(workflow, str)
                    ):
                        workflows[checkpoint, task, tool] = workflow
            for address in self.visible:
                origin = address.get("origin") or {}
                if (
                    not isinstance(origin, dict)
                    or origin.get("kind") != "task-notification"
                    or origin.get("producer") != "session-task"
                ):
                    continue
                execution = origin.get("runId")
                if not isinstance(execution, str) or not re.fullmatch(
                    r"[\w-]{1,128}", execution, re.ASCII
                ):
                    continue
                stream.seek(address["offset"])
                row = json.loads(stream.readline())
                if (row.get("uuid"), row.get("sessionId")) != (address["uuid"], self.thread):
                    raise SessionMismatch("The native Claude notification changed")
                if (row.get("promptSource"), row.get("rowSource"), row.get("turnOrigin")) != (
                    "system",
                    "recorded",
                    "task_notification",
                ):
                    continue
                content = (row.get("message") or {}).get("content")
                parts = content if isinstance(content, list) else [{"text": content}]
                for part in parts:
                    note = part.get("text") if isinstance(part, dict) else None
                    if not isinstance(note, str) or not note.startswith("<task-notification>"):
                        continue
                    # Only the native header identifies the task. The agent's result may contain arbitrary markup.
                    header, end, _ = note[:1024].partition("</tool-use-id>")
                    if not end:
                        continue
                    try:
                        message = ElementTree.fromstring(header + end + "</task-notification>")
                    except ElementTree.ParseError:
                        continue
                    if [node.tag for node in message] != ["task-id", "tool-use-id"]:
                        continue
                    task, tool = message[0].text, message[1].text
                    if task and tool:
                        notifications.setdefault((task, tool), set()).add(execution)

        folder = path.parent / self.thread
        complete = True
        candidates = [(child, f"agent:{child}", folder / "subagents") for child in direct]
        packets: list[dict[str, Any]] = []
        for (run, task, tool), name in workflows.items():
            try:
                data = json.loads((folder / "workflows" / f"{run}.json").read_bytes())
            except (OSError, ValueError):
                complete = False
                continue
            if (
                not isinstance(data, dict)
                or data.get("runId") != run
                or data.get("taskId") != task
                or data.get("workflowName") != name
                or not isinstance(data.get("workflowProgress"), list)
            ):
                complete = False
                continue
            runs = notifications.get((task, tool), set())
            if len(runs) == 1 and data.get("status") in (
                "completed",
                "failed",
                "killed",
                "stopped",
            ):
                packets.append(
                    {
                        "task_id": task,
                        "run_id": next(iter(runs)),
                        "tool_use_id": tool,
                        "task_type": "local_workflow",
                        "workflow_name": name,
                        "status": data["status"],
                        "workflow_progress": data["workflowProgress"],
                    }
                )
            else:
                complete = False
            for phase in data["workflowProgress"]:
                if (
                    not isinstance(phase, dict)
                    or phase.get("type") != "workflow_agent"
                    or not isinstance(child := phase.get("agentId"), str)
                    or not re.fullmatch(r"[\w-]{1,128}", child, re.ASCII)
                    or type(index := phase.get("index")) is not int
                    or index < 1
                ):
                    continue
                work = (
                    workflow_member_id(f"{task}/{next(iter(runs))}", index, phase.get("attempt"))
                    if len(runs) == 1
                    else f"agent:{child}"
                )
                candidates.append((child, work, folder / "subagents" / "workflows" / run))
                complete &= len(runs) == 1

        bindings = {(child, work) for child, work, _ in candidates}
        child_claims = Counter(child for child, _ in bindings)
        work_claims = Counter(work for _, work in bindings)
        result: dict[str, str] = {}
        distinct = set(candidates)
        path_claims = Counter(child for child, _, _ in distinct)
        for child, work, directory in distinct:
            if child_claims[child] != 1 or work_claims[work] != 1:
                complete = False
                continue
            journal = directory / f"agent-{child}.jsonl"
            try:
                with journal.open("rb") as stream:
                    header = json.loads(stream.readline())
            except (OSError, ValueError):
                complete = False
                continue
            if not isinstance(header, dict) or header.get("agentId") != child:
                complete = False
                continue
            if header.get("type") == "fork-context-ref":
                session = header.get("parentSessionId")
            elif header.get("type") in ("user", "assistant") and header.get("isSidechain") is True:
                session = header.get("sessionId")
            else:
                complete = False
                continue
            if session != self.thread:
                complete = False
                continue
            result[child] = work
            if child_journals is not None and path_claims[child] == 1:
                child_journals[child] = journal
        for packet in packets:
            root = packet["task_id"] + "/" + packet["run_id"]
            checked = []
            for item in packet["workflow_progress"]:
                if (
                    not isinstance(item, dict)
                    or type(index := item.get("index")) is not int
                    or index < 1
                ):
                    complete = False
                    continue
                if (
                    item.get("type") == "workflow_agent"
                    and (child := item.get("agentId"))
                    and (
                        not isinstance(child, str)
                        or result.get(child) != workflow_member_id(root, index, item.get("attempt"))
                    )
                ):
                    complete = False
                    continue
                checked.append(item)
            packet["workflow_progress"] = checked
        return result, packets, complete

    def child_records(
        self, child: str, work: str, messages: list[Any]
    ) -> dict[str, list[dict[str, Any]]]:
        """Join file effects and approval notes to the SDK's selected child conversation."""
        selected = {msg.uuid: msg for msg in messages if msg.session_id == self.thread}
        if not selected:
            return child_items(self.thread, child, work, messages)
        journals: dict[str, Path] = {}
        self.retained_work(child_journals=journals)
        path = journals.get(child)
        if path is None:
            return child_items(self.thread, child, work, messages)
        records: dict[str, dict[str, Any]] = {}
        nodes: dict[str, dict[str, Any]] = {}
        try:
            with path.open("rb") as stream:
                for line in stream:
                    if not line.endswith(b"\n"):
                        break
                    row = json.loads(line)
                    if (
                        not isinstance(row, dict)
                        or (kind := row.get("type"))
                        not in ("user", "assistant", "progress", "system", "attachment")
                        or not isinstance(item := row.get("uuid"), str)
                    ):
                        continue
                    if item in nodes:
                        raise SessionMismatch("The native Claude child item is not unique")
                    local = row.get("sessionId") == self.thread and row.get("isSidechain") is True
                    owned = local and row.get("agentId") == child
                    nodes[item] = {
                        "type": kind,
                        "uuid": item,
                        "parentUuid": row.get("parentUuid"),
                        "owned": owned,
                        "offset": len(nodes),
                        **(_tool_edge(row) if owned else {}),
                    }
                    if (
                        owned
                        and kind in ("user", "assistant", "attachment")
                        or local
                        and "agentId" not in row
                        and item in selected
                    ):
                        records[item] = row
        except (OSError, ValueError):
            return child_items(self.thread, child, work, messages)

        # The SDK's leaf pins this read even if the child has since written another reply.
        leaf = nodes.get(messages[-1].uuid)
        prefix = list(nodes.values())[: leaf["offset"] + 1] if leaf else []
        chain = self.child_chain(prefix)
        if [n["uuid"] for n in chain if n["type"] in ("user", "assistant")] != list(selected):
            raise SessionMismatch("The native Claude child conversation changed while reading it")
        chain = _parallel_rows(prefix, chain)

        # Include a note already durable after the selected leaf, along its unique owned tail.
        tails: dict[str, list[dict[str, Any]]] = defaultdict(list)
        for node in nodes.values():
            tails[node["parentUuid"]].append(node)
        while chain and len(tail := tails.get(chain[-1]["uuid"], [])) == 1:
            node = tail[0]
            if (
                not node["owned"]
                or node["type"] != "attachment"
                or node["offset"] <= chain[-1]["offset"]
            ):
                break
            chain.append(node)

        ordered = []
        effects: dict[str, tuple[Any, bool]] = {}
        notes: dict[str, str] = {}
        calls: dict[str, Any] = {}
        bash_calls: set[str] = set()
        for node in chain:
            item, kind = node["uuid"], node["type"]
            row = records.get(item, {})
            if kind == "attachment":
                attachment = row.get("attachment")
                if (
                    isinstance(attachment, dict)
                    and (text := retained_guidance(attachment)) is not None
                    and attachment["toolUseID"] in bash_calls
                ):
                    notes[item] = text
                continue
            if kind not in ("user", "assistant"):
                continue
            message = row.get("message")
            msg = selected.get(item)
            if msg is None:
                msg = SimpleNamespace(type=kind, uuid=item, session_id=self.thread, message=message)
            ordered.append(msg)
            if not isinstance(message, dict) or message.get("content") != msg.message.get(
                "content"
            ):
                continue
            if kind == "assistant":
                calls[item] = message.get("content")
                if node["owned"] and isinstance(parts := calls[item], list):
                    bash_calls.update(
                        part["id"]
                        for part in parts
                        if isinstance(part, dict)
                        and part.get("type") == "tool_use"
                        and part.get("name") == "Bash"
                        and isinstance(part.get("id"), str)
                    )
                continue
            result = row.get("toolUseResult")
            if isinstance(result, dict) and isinstance(result.get("structuredPatch"), list):
                effects[item] = result, False
            elif (rejected := _rejected_tool(row)) and _file_edit_call(
                calls.get(rejected[0]), rejected[1]
            ):
                effects[item] = None, True
        rows = child_items(self.thread, child, work, ordered, effects)
        if not notes:
            return rows
        visible = {}
        for node in chain:
            item = node["uuid"]
            if item in rows:
                visible[item] = rows[item]
            elif item in notes:
                note = block(
                    "claude",
                    self.thread,
                    child,
                    f"agent:{child}/{item}/status",
                    "status",
                    None,
                    notes[item],
                )
                note["workId"] = work
                visible[item] = [note]
        return visible

    def fork_boundary(self, turn: str = "") -> tuple[str, str] | None:
        """Return the terminal assistant message of one actual, completed turn."""
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            if turn:
                positions = self.finished.get(turn, ())
                if not positions:
                    return None
                row = self.visible[positions[-1]]
                return row["turn"], row["uuid"]
            for row in reversed(self.visible):
                if row["finished"]:
                    return row["turn"], row["uuid"]
            return "", ""

    def fork_tip(self) -> tuple[str | None] | None:
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            if self.last_cut is None:
                return None
            return (self.visible[-1]["uuid"] if self.visible else None,)

    def turn_for_item(self, item: str) -> str | None:
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            index = self.positions.get(item)
            return self.visible[index]["turn"] if index is not None else None

    def observed_replies(self, items: tuple[str, ...]) -> list[dict[str, Any]]:
        """Read only the observed content slots still on this thread's canonical branch."""
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return []
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            rows = []
            selected = set(items)
            for item in dict.fromkeys(slot.rsplit("/", 1)[0] for slot in items):
                index = self.review_positions.get(item)
                if index is not None and self.review_rows[index]["type"] == "assistant":
                    rows.extend(
                        row for row in self._blocks(stream, self.review_rows[index])
                        if row["id"] in selected and row["source"]["itemKind"] == "assistant"
                    )
            return rows

    def _blocks(
        self,
        stream: BinaryIO,
        addr: dict[str, Any],
        expected_digest: str | None = None,
        committed_images: tuple[PartDigest, ...] | None = None,
    ) -> list[dict[str, Any]]:
        stream.seek(addr["offset"])
        raw = stream.readline()
        row = json.loads(raw)
        if row.get("uuid") != addr["uuid"] or row.get("sessionId") != self.thread:
            raise SessionMismatch("The native Claude item changed")
        projected = self._project_blocks(stream, addr, row, expected_digest, committed_images)
        for index, block in enumerate(projected):
            if "step" not in block:
                typed_row(block, "step", {"verb": "sys", "object": block["visibleText"].partition("\n")[0]},
                          actor="harness", timestamp=addr.get("timestamp"))
            if type(block) is dict:
                projected[index] = ProviderRecord(block, raw)
            else:
                block.raw = raw
        return projected

    def _project_blocks(
        self,
        stream: BinaryIO,
        addr: dict[str, Any],
        row: dict[str, Any],
        expected_digest: str | None,
        committed_images: tuple[PartDigest, ...] | None,
    ) -> list[dict[str, Any]]:
        if addr.get("compaction"):
            return [compaction_block(self.thread, addr["uuid"])]
        if addr.get("away_summary"):
            return [away_summary_block(self.thread, addr["uuid"], row["content"], archived=True)]
        if addr.get("goal_warning"):
            return [
                block(
                    "claude",
                    self.thread,
                    addr["turn"],
                    addr["uuid"] + "/status",
                    "status",
                    None,
                    row["content"],
                )
            ]
        if addr.get("approval_guidance"):
            text = retained_guidance(row.get("attachment"))
            if text:
                return [
                    block(
                        "claude",
                        self.thread,
                        addr["turn"],
                        addr["uuid"] + "/status",
                        "status",
                        None,
                        text,
                    )
                ]
            raise SessionMismatch("The stored Claude approval guidance changed")
        if goal := addr.get("goal"):
            body = [str(goal["condition"])]
            if isinstance(reason := goal.get("reason"), str) and reason:
                body.append(reason)
            for key in ("iterations", "durationMs", "tokens"):
                if type(goal.get(key)) is int:
                    body.append(f"{key}: {goal[key]}")
            return [
                block(
                    "claude",
                    self.thread,
                    addr["turn"],
                    addr["uuid"] + "/status",
                    "status",
                    None,
                    "\n".join(body),
                )
            ]
        if command := addr.get("command"):
            if command.get("command") == "heapdump":
                # Its raw native output names private host artifacts. The live
                # diagnostic control publishes the verified numeric readback.
                return []
            text = row.get("content")
            if not isinstance(text, str) or not text:
                return []
            return [command_block(self.thread, addr["turn"], addr["uuid"], text)]
        if addr["type"] not in ("user", "assistant"):
            kind = row.get("subtype") or addr["type"]
            value = row.get("content") or row.get("summary") or row.get("description")
            return [activity("claude", self.thread, addr["turn"], addr["uuid"], str(kind),
                             "sys" if addr["type"] in ("system", "progress") else "other",
                             str(kind).replace("_", " "), text=value if isinstance(value, str) else "",
                             timestamp=addr.get("timestamp"))]
        content = row["attachment"]["prompt"] if addr["steer"] else row["message"].get("content")
        if expected_digest is not None:
            observed = claude_input_digest(content)
            if observed is None:
                return []
            if observed != expected_digest:
                if committed_images is not None:
                    if claude_input_digest(content, committed_images) != expected_digest:
                        return []
                elif not self._matches_original_images(stream, row, content, expected_digest):
                    return []
        root = addr["turn"]
        # A root can hold several replies. An item's enclosing reply is the
        # first finished native assistant row at or after it on the main chain.
        # Later replies therefore cannot change previously sealed context.
        end = addr.get("review_cutoff", "")
        if not end:
            endings = self.finished.get(root, [])
            finish = bisect_left(endings, self.positions[addr["uuid"]])
            end = self.visible[endings[finish]]["uuid"] if finish < len(endings) else ""
        declined = False
        rejected = _rejected_tool(row)
        if rejected and (index := self.review_positions.get(rejected[0])) is not None:
            call = self.review_rows[index]
            if (
                call["type"] == "assistant"
                and call["turn"] == root
                and call["offset"] < addr["offset"]
            ):
                stream.seek(call["offset"])
                source = json.loads(stream.readline())
                if (source.get("uuid"), source.get("sessionId")) != (rejected[0], self.thread):
                    raise SessionMismatch("The native Claude edit changed")
                declined = _file_edit_call(
                    (source.get("message") or {}).get("content"), rejected[1]
                )
        sent_calls = None
        write_calls = ()
        if edge := addr.get("parallel_result"):
            source_index = self.review_positions.get(edge[0])
            if source_index is not None and (source := self.review_rows[source_index])["turn"] == root:
                sent_calls = source.get("sent_calls")
                write_calls = source.get("write_calls", ())
        outputs = {}
        if calling := addr.get("parallel_call"):
            for call in calling[1]:
                result = self.figure_results.get((addr["uuid"], call))
                if result is None or result["turn"] != root:
                    continue
                stream.seek(result["offset"])
                native = json.loads(stream.readline())
                if native.get("uuid") != result["uuid"] or native.get("sessionId") != self.thread:
                    raise SessionMismatch("The native Claude tool result changed")
                if (addr["uuid"], call) in _tool_edge(native).get("figure_results", ()):
                    returned = tool_outputs(native["message"]["content"], native.get("toolUseResult"))
                    outputs[call] = returned[call]
        return content_blocks(
            self.thread,
            root,
            addr["uuid"],
            addr["type"],
            content,
            end,
            tool_result=row.get("toolUseResult"),
            sent_calls=sent_calls,
            write_calls=write_calls,
            declined=declined,
            outputs=outputs,
            timestamp=addr.get("timestamp"),
        )

    def page(
        self,
        cursor: str,
        direction: str = "asc",
        cancelled: Callable[[], bool] | None = None,
    ) -> dict[str, Any]:
        with self.lock:
            if cancelled and cancelled():
                raise CancelledError
            path = self.locate(self.thread, str(self.cwd))
            if path is None:
                if cursor:
                    raise SessionMismatch("The continued Claude thread disappeared")
                return {"blocks": [], "next_cursor": ""}
            with path.open("rb") as stream:
                self._refresh(stream, cancelled)
                if cancelled and cancelled():
                    raise CancelledError
                step = 1 if direction == "asc" else -1
                single = cursor.startswith("row:")
                key = cursor.removeprefix("row:")
                rows = self.review_rows
                index = (
                    self.review_positions.get(key)
                    if cursor
                    else (0 if step == 1 else len(rows) - 1)
                )
                if index is None:
                    raise SessionMismatch("The continued Claude item disappeared")
                previous = (
                    rows[index + 1]["uuid"] if step == -1 and 0 <= index + 1 < len(rows) else ""
                )
                blocks = []
                completions = []
                turns = {}
                read_bytes = 0
                for _ in range(1 if single else 16):
                    if cancelled and cancelled():
                        raise CancelledError
                    if not 0 <= index < len(rows):
                        break
                    addr = rows[index]
                    # A large native message travels alone through the byte windower.
                    if read_bytes and read_bytes + addr["length"] > 65536:
                        break
                    items = self._blocks(stream, addr)
                    root = addr.get("turn")
                    if root and root not in turns:
                        record = {"id": root}
                        if (start := self.review_positions.get(root)) is not None:
                            prompt = rows[start]
                            if prompt["starts"] and (stamp := review_timestamp(prompt.get("timestamp"))):
                                record["startedAt"] = stamp
                        ending = None
                        if finished := self.finished.get(root):
                            last = finished[-1]
                            if last + 1 == len(self.visible) or self.visible[last + 1].get("turn") != root:
                                ending = self.visible[last]
                        elif (end := self.review_positions.get(addr.get("review_cutoff", ""))) is not None:
                            ending = rows[end]
                        if ending:
                            record["state"] = "failed" if ending.get("error") else "done"
                            if stamp := review_timestamp(ending.get("timestamp")):
                                record["endedAt"] = stamp
                        turns[root] = record
                    blocks.extend(items if step == 1 else reversed(items))
                    if items and addr.get("review_finishes_turn"):
                        completions.append(addr["uuid"])
                    read_bytes += addr["length"]
                    index += step
                if cancelled and cancelled():
                    raise CancelledError
                following = rows[index]["uuid"] if 0 <= index < len(rows) else ""
                return {
                    "blocks": blocks,
                    "turns": list(turns.values()),
                    "next_cursor": (f"row:{following}" if single else following)
                    if following
                    else "",
                    "previous_cursor": f"row:{previous}" if previous else "",
                    **({"preserved_completions": completions} if completions else {}),
                }

    def prior_inputs(
        self, path: Path, actions: InputBindings, project: str | None
    ) -> tuple[list[TimedInput], bool]:
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            matches: list[TimedInput] = []
            partial = False
            by_row: dict[tuple[str, str], set[str]] = defaultdict(set)
            for binding in actions.values():
                native_row = binding.item.partition("/")[0]
                by_row[binding.root, native_row].add(binding.item)
            for addr in reversed(self.visible):
                items = by_row.get((addr["turn"], addr["uuid"]))
                if addr["type"] != "user" or not items:
                    continue
                stream.seek(addr["offset"])
                row = json.loads(stream.readline())
                if row.get("uuid") != addr["uuid"] or row.get("sessionId") != self.thread:
                    raise SessionMismatch("The native Claude item changed")
                if project is not None and row.get("cwd") != project:
                    continue
                content = (
                    row["attachment"]["prompt"] if addr["steer"] else row["message"]["content"]
                )
                if not any(
                    item["source"]["item"] in items
                    for item in content_blocks(
                        self.thread, addr["turn"], addr["uuid"], "user", content
                    )
                ):
                    continue
                if text := native_input_text(content, claude=True):
                    try:
                        stamp = int(datetime.fromisoformat(row["timestamp"]).timestamp() * 1000)
                    except (KeyError, TypeError, ValueError):
                        stamp = 0
                        partial = True
                    matches.append((stamp, text))
            return matches, partial

    def latest_context(self, request_start: tuple[str, str, int] | None) -> ClaudeContextSample | None:
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            for addr in reversed(self.visible):
                if not addr.get("compaction") and addr["type"] != "assistant":
                    continue
                stream.seek(addr["offset"])
                row = json.loads(stream.readline())
                if row.get("uuid") != addr["uuid"] or row.get("sessionId") != self.thread:
                    raise SessionMismatch("The native Claude context source changed")
                completed = self.visible[-1]["turn"] == addr["turn"] and addr["turn"] in self.finished
                sample = context_sample(self.thread, addr, row, completed, request_start)
                if sample is not None or addr.get("compaction") or row.get("isApiErrorMessage"):
                    return sample
            return None

    def _matches_original_images(
        self, stream: BinaryIO, user: dict[str, Any], content: object, expected: str
    ) -> bool:
        """Claude may resize an image in the user row and retain its original in a turn companion."""
        ids = user.get("imagePasteIds")
        prompt = user.get("promptId")
        if (
            user.get("rowSource") != "local"
            or not isinstance(prompt, str)
            or not prompt
            or not isinstance(ids, list)
            or not ids
            or any(type(ident) is not int or ident <= 0 for ident in ids)
            or len(set(ids)) != len(ids)
        ):
            return False
        # Follow only this user's native attachment chain. A later user or assistant
        # starts a different causal scope, even if the same image was selected there.
        parents = {user["uuid"]}
        for addr in self.rows:
            if (
                addr["parentUuid"] not in parents
                or not addr["local"]
                or addr["isSidechain"]
                or addr["teamName"]
            ):
                continue
            if addr["type"] == "attachment":
                parents.add(addr["uuid"])
                continue
            if addr["type"] != "user" or not addr["isMeta"]:
                continue
            stream.seek(addr["offset"])
            companion = json.loads(stream.readline())
            if (
                companion.get("uuid") != addr["uuid"]
                or companion.get("sessionId") != self.thread
                or companion.get("turnCompanion") is not True
                or companion.get("rowSource") != "local"
                or companion.get("promptId") != prompt
            ):
                continue
            parts = (companion.get("message") or {}).get("content")
            if not isinstance(parts, list) or len(parts) != len(ids):
                continue
            originals: list[PartDigest] = []
            for ident, part in zip(ids, parts, strict=True):
                if not isinstance(part, dict) or part.get("type") != "text":
                    break
                cue = part.get("text")
                # When Claude resized this image, its native source citation
                # also includes the coordinate transform for the displayed copy.
                if not isinstance(cue, str) or not (match := re.fullmatch(
                    r"\[Image: source: (.+?)(?:, original \d+x\d+, displayed at \d+x\d+\. "
                    r"Multiply coordinates by \d+(?:\.\d+)? to map to original image\.)?\]",
                    cue,
                )):
                    break
                path = Path(match[1])
                if (
                    not path.is_absolute()
                    or path.parent.name != "images"
                    or path.parent.parent.name != self.thread
                    or path.stem != str(ident)
                    or not (fingerprint := original_image_digest(path))
                ):
                    break
                originals.append(fingerprint)
            else:
                return claude_input_digest(content, tuple(originals)) == expected
        return False

    def delivery_position(
        self, action: str, expected_digest: str | None = None, expected: ComposedInput | None = None
    ) -> tuple[str, str] | None:
        if expected is not None and composed_digest(expected) != expected_digest:
            return None
        native = claude_steer_id(action, expected)
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            candidates = [
                addr
                for addr in self.visible
                if addr["type"] == "user"
                and (addr["uuid"] in (action, native) or addr.get("steer") in (action, native))
            ]
            if len(candidates) != 1:
                return None
            addr = candidates[0]
            originals = None
            if expected is not None and native != action and (addr.get("steer") or addr["uuid"]) == native:
                # This acknowledged native id commits to the ordered pre-conversion input.
                # Claude retains only its resized representation for a busy-turn delivery.
                originals = tuple(
                    (a.kind, a.media_type, a.sha256) for a in expected.attachments if a.kind == "image"
                )
            items = self._blocks(stream, addr, expected_digest, originals)
            for item in items:
                if item["source"]["itemKind"] in ("user", "image", "document", "audio"):
                    return candidates[0]["turn"], item["source"]["item"]
            return None

    def active_tool_turn(self, call: str) -> tuple[str, dict[str, Any] | None] | None:
        """Locate the native tool in the unfinished main-chain turn."""
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            if not self.visible or (root := self.visible[-1]["turn"]) in self.finished:
                return None
            for row in reversed(self.visible):
                if row["turn"] != root:
                    break
                if (tool := row.get("parallel_call")) and call in tool[1]:
                    start = self.positions.get(root)
                    return root, self.visible[start].get("origin") if start is not None else None
            return None

    def active_automatic(self, item: str) -> tuple[str, dict[str, Any]] | None:
        """The unfinished main-chain root that owns this exact live SDK message."""
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            if (member := self.positions.get(item)) is None:
                return None
            root = self.visible[member]["turn"]
            if root != self.visible[-1]["turn"] or root in self.finished:
                return None
            address = self.positions.get(root)
            origin = self.visible[address]["origin"] if address is not None else None
            if isinstance(origin, dict) and origin.get("kind") not in (None, "human"):
                return root, origin
            return None

    def _tool_receipts(
        self,
        stream: BinaryIO,
        start: int = 0,
        turn: str = "",
        *,
        archive: bool = False,
        file_cwd: str = "",
    ) -> Iterator[tuple[str, str, dict[str, Any], Any]]:
        rows = self.review_rows if archive else self.visible
        names = ("Write", "Edit") if file_cwd else ("Agent", "Task", "Workflow")
        calls: dict[str, tuple[str, str, str, Any]] = {}
        for index in range(start, len(rows)):
            address = rows[index]
            if turn and address["turn"] != turn:
                return
            if file_cwd:
                if not (address.get("parallel_call") or address.get("parallel_result")):
                    continue
            elif not address.get("agent_tool"):
                continue
            stream.seek(address["offset"])
            row = json.loads(stream.readline())
            if row.get("uuid") != address["uuid"] or row.get("sessionId") != self.thread:
                raise SessionMismatch("The native Claude item changed")
            if file_cwd and row.get("cwd") != file_cwd:
                continue
            parts = (row.get("message") or {}).get("content")
            if not isinstance(parts, list):
                continue
            for part in parts:
                if not isinstance(part, dict):
                    continue
                name = part.get("name")
                if (
                    row["type"] == "assistant"
                    and part.get("type") == "tool_use"
                    and isinstance(name, str)
                    and name in names
                    and isinstance(tool := part.get("id"), str)
                ):
                    calls[tool] = name, address["turn"], address["uuid"], part.get("input")
                    continue
                tool = part.get("tool_use_id")
                if (
                    row["type"] != "user"
                    or part.get("type") != "tool_result"
                    or part.get("is_error")
                    or not isinstance(tool, str)
                    or tool not in calls
                ):
                    continue
                name, root, source, inputs = calls[tool]
                result = row.get("toolUseResult")
                if (
                    root == address["turn"]
                    and source == row.get("sourceToolAssistantUUID")
                    and isinstance(result, dict)
                ):
                    yield name, tool, result, inputs

    def project_init_results(
        self, action: str, cwd: Path
    ) -> list[tuple[str, str, dict[str, Any], Any]]:
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            raise SessionMismatch("The requested Claude conversation has no journal")
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            start = self.positions.get(action)
            if start is None:
                raise SessionMismatch("The Claude project initialization item is missing")
            return list(self._tool_receipts(stream, start, action, file_cwd=str(cwd)))

    def workflow_inspection(self, task: str, tool: str) -> dict[str, Any]:
        """Read the run bound to one retained Workflow call in this workspace."""
        path = self.locate(self.thread, str(self.cwd))
        if path is None or not tool:
            return {}
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            candidates = [
                (receipt, inputs)
                for name, owner, receipt, inputs in self._tool_receipts(stream)
                if name == "Workflow" and owner == tool and receipt.get("taskId") == task
            ]
            if len(candidates) != 1:
                return {}
        receipt, inputs = candidates[0]
        archive = receipt.get("runId")
        if not isinstance(archive, str) or not re.fullmatch(r"wf_[\w-]{1,128}", archive, re.ASCII):
            return {}
        folder = path.parent / self.thread
        result: dict[str, Any] = {
            "archiveId": archive,
            "workflowName": receipt.get("workflowName"),
        }
        try:
            with (folder / "workflows" / f"{archive}.json").open("rb") as stream:
                contents = stream.read(8 * 1024 * 1024 + 1)
                data = json.loads(contents) if len(contents) <= 8 * 1024 * 1024 else None
        except (OSError, ValueError):
            data = None
        if isinstance(data, dict) and (
            data.get("runId"),
            data.get("taskId"),
            data.get("workflowName"),
        ) == (archive, task, receipt.get("workflowName")):
            return {**data, **result}

        # Before settlement the provider can already have retained the run script.
        # A path in a tool receipt by itself does not authorize reading outside the session.
        source = receipt.get("scriptPath")
        if isinstance(source, str):
            try:
                script = Path(source).resolve(strict=True)
                if script.is_relative_to(folder.resolve(strict=True)):
                    with script.open("rb") as stream:
                        contents = stream.read(192 * 1024 + 1)
                    if len(contents) <= 192 * 1024:
                        result["script"] = contents.decode("utf-8")
            except (OSError, ValueError):
                pass
        if (
            "script" not in result
            and isinstance(inputs, dict)
            and isinstance(inputs.get("script"), str)
        ):
            result["script"] = inputs["script"]
        return result

    def workflow_result(self, action: str, name: str) -> dict[str, str] | None:
        """Bind the command to the Workflow call and its native task + script receipt."""
        path = self.locate(self.thread, str(self.cwd))
        if path is None:
            return None
        with self.lock, path.open("rb") as stream:
            self._refresh(stream)
            start = self.positions.get(action)
            if start is None:
                return None
            for call, tool, result, inputs in self._tool_receipts(stream, start, action):
                if (
                    call == "Workflow"
                    and isinstance(inputs, dict)
                    and (
                        inputs.get("name") == name and "script" not in inputs
                        if name
                        else isinstance(inputs.get("script"), str)
                        and inputs["script"].strip()
                        and "name" not in inputs
                    )
                    and all(
                        isinstance(result.get(k), str) and result[k]
                        for k in ("workflowName", "taskId")
                    )
                    and (not name or result["workflowName"] == name)
                ):
                    return {
                        "toolUseId": tool,
                        **{
                            k: result[k]
                            for k in ("taskId", "workflowName", "runId", "scriptPath")
                            if isinstance(result.get(k), str)
                        },
                    }
            return None
