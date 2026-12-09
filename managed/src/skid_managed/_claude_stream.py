"""An observed Claude message before its native assistant record arrives."""

from __future__ import annotations

import json
from collections.abc import Iterator
from dataclasses import dataclass, field
from typing import Any, Literal

from ._review_items import display_json, visible_text
from ._review_steps import Verb, activity


@dataclass
class _Words:
    kind: Literal["text", "thinking"]
    text: str
    raw: bytes | None
    timestamp: object


@dataclass
class _Tool:
    kind: Literal["tool_use", "server_tool_use", "mcp_tool_use"]
    id: str
    name: str
    initial: dict[str, Any]
    raw: bytes | None
    timestamp: object
    fragments: list[tuple[str, bytes | None, object]] = field(default_factory=list)

    def covered_by(self, part: dict[str, Any]) -> bool:
        if (
            part.get("type") != self.kind or part.get("id") != self.id
            or part.get("name") != self.name or not isinstance(final := part.get("input"), dict)
        ):
            return False
        try:
            canonical = json.dumps(final, sort_keys=True, allow_nan=False)
            if self.initial and json.dumps(self.initial, sort_keys=True, allow_nan=False) != canonical:
                return False
            # Parse only for exact equality with a completed native input.
            # An invalid or ambiguous argument is shown solely through its native frames.
            observed = (
                json.loads("".join(text for text, _, _ in self.fragments), object_pairs_hook=_unique_object)
                if self.fragments else self.initial
            )
            return json.dumps(observed, sort_keys=True, allow_nan=False) == canonical
        except (ValueError, RecursionError):
            return False


def _unique_object(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    result = dict(pairs)
    if len(result) != len(pairs):
        raise ValueError("ambiguous tool input")
    return result


@dataclass
class _Frame:
    index: int
    envelope: Literal["start", "delta"]
    kind: str
    payload: dict[str, Any]
    raw: bytes | None
    timestamp: object

    def covered_by(self, part: object) -> bool:
        if not isinstance(part, dict):
            return False
        if self.envelope == "start":
            return display_json(part) == display_json(self.payload)
        if (
            self.kind == "citations_delta" and part.get("type") == "text" and "citation" in self.payload
            and isinstance(citations := part.get("citations"), list)
        ):
            citation = display_json(self.payload["citation"])
            return any(display_json(item) == citation for item in citations)
        return False


@dataclass(frozen=True)
class _ModelDelta:
    delta: dict[str, Any]
    usage: dict[str, Any]
    raw: bytes | None
    timestamp: object

    def covered_by(self, native: dict[str, Any]) -> bool:
        usage = native.get("usage")
        return isinstance(usage, dict) and all(
            value is None or key in final and display_json(final[key]) == display_json(value)
            for observed, final in ((self.delta, native), (self.usage, usage))
            for key, value in observed.items()
        )


class ClaudeStream:
    def __init__(self, row: dict[str, Any], model_id: str, byte_budget: int) -> None:
        self.row = row
        self.model_id = model_id
        self._blocks: dict[int, _Words | _Tool] = {}
        self._frames: list[_Frame] = []
        self._deltas: list[_ModelDelta] = []
        self._remaining: int | None = byte_budget

    @property
    def pending(self) -> bool:
        return bool(self._frames or self._deltas) or any(
            isinstance(block, _Tool) or block.text for block in self._blocks.values()
        )

    def _refresh_reply(self) -> None:
        self.row["visibleText"] = visible_text("\n".join(
            block.text for _, block in sorted(self._blocks.items())
            if isinstance(block, _Words) and block.kind == "text" and block.text
        ))

    def observe(self, event: dict[str, Any], raw: bytes | None, timestamp: object) -> bool:
        """False once if the native stream window overflows its working budget."""
        if self._remaining is None:
            return True
        size = len(raw) if raw is not None else len(display_json(event).encode())
        if size > self._remaining:
            self._remaining = None
            return False
        self._remaining -= size
        if event.get("type") == "message_delta":
            if isinstance(delta := event.get("delta"), dict) and isinstance(usage := event.get("usage"), dict):
                self._deltas.append(_ModelDelta(delta, usage, raw, timestamp))
            return True
        index = event.get("index")
        if type(index) is not int or index < 0:
            return True
        block = self._blocks.get(index)
        match event:
            case {"type": "content_block_start", "content_block": part} if block is None:
                match part:
                    case {"type": "text", "text": str(text)} if text:
                        self._blocks[index] = _Words("text", text, raw, timestamp)
                        self._refresh_reply()
                    case {"type": "thinking", "thinking": str(text)} if text:
                        self._blocks[index] = _Words("thinking", text, raw, timestamp)
                    case {"type": ("tool_use" | "server_tool_use" | "mcp_tool_use") as kind,
                          "id": str(ident), "name": str(name), "input": dict(initial)}:
                        self._blocks[index] = _Tool(kind, ident, name, initial, raw, timestamp)
                    case {"type": str(kind)} if kind not in ("text", "thinking"):
                        self._frames.append(_Frame(index, "start", kind, part, raw, timestamp))
            case {"type": "content_block_delta", "delta": delta}:
                match delta:
                    case {"type": "text_delta", "text": str(text)} if text:
                        self._append(index, "text", text, raw, timestamp)
                        self._refresh_reply()
                    case {"type": "thinking_delta", "thinking": str(text)} if text:
                        self._append(index, "thinking", text, raw, timestamp)
                    case {"type": "input_json_delta", "partial_json": str(text)} if isinstance(block, _Tool):
                        block.fragments.append((text, raw, timestamp))
                    case {"type": str(kind)} if kind not in ("text_delta", "thinking_delta", "signature_delta"):
                        self._frames.append(_Frame(index, "delta", kind, delta, raw, timestamp))
        return True

    def _append(
        self, index: int, kind: Literal["text", "thinking"], text: str,
        raw: bytes | None, timestamp: object,
    ) -> None:
        block = self._blocks.get(index)
        if block is None:
            self._blocks[index] = _Words(kind, text, raw, timestamp)
        elif isinstance(block, _Words) and block.kind == kind:
            block.text += text
            if raw is not None:
                block.raw = raw
                # Dict order keeps the last contributing frame without a second clock.
                self._blocks[index] = self._blocks.pop(index)

    def coalesce(self, parts: object) -> None:
        if not isinstance(parts, list):
            return
        for index, block in tuple(self._blocks.items()):
            if index >= len(parts) or not isinstance(part := parts[index], dict):
                continue
            if isinstance(block, _Tool):
                covered = block.covered_by(part)
            else:
                covered = (
                    part.get("type") == block.kind
                    and isinstance(text := part.get(block.kind), str) and text.startswith(block.text)
                )
            if covered:
                del self._blocks[index]
        self._frames = [frame for frame in self._frames
                        if frame.index >= len(parts) or not frame.covered_by(parts[frame.index])]
        self._refresh_reply()

    def coalesce_usage(self, native: dict[str, Any]) -> None:
        self._deltas = [delta for delta in self._deltas if not delta.covered_by(native)]

    def incomplete(self, *, include_reply: bool) -> Iterator[tuple[dict[str, Any], bytes | None]]:
        source = self.row["source"]

        def step(
            suffix: str, kind: str, verb: Verb, title: str, text: str = "", timestamp: object = None,
        ) -> dict[str, Any]:
            row = activity("claude", source["thread"], source["turn"], source["item"] + suffix, kind,
                           verb, title, text=text, timestamp=timestamp, state="unknown", app_only=True)
            row["step"]["actor"] = self.row["step"]["actor"]
            if work := self.row.get("workId"):
                row["workId"] = work
            if child := source.get("ledgerChild"):
                row["source"]["ledgerChild"] = child
            return row

        if include_reply and (text := self.row["visibleText"]):
            row = step("", "incomplete_reply", "other", "incomplete reply", text)
            row["step"]["at"] = self.row["step"]["at"]
            raw = next((block.raw for block in reversed(self._blocks.values())
                        if isinstance(block, _Words) and block.kind == "text" and block.raw is not None), None)
            yield row, raw
        for index, block in sorted(self._blocks.items()):
            address = f"/content/{index}"
            if isinstance(block, _Words):
                if block.kind == "thinking":
                    yield step(address, "incomplete_thinking", "think", "incomplete reasoning",
                               block.text, block.timestamp), block.raw
                continue
            yield step(address, "incomplete_tool_start", "call", f"incomplete tool call · {block.name}",
                       timestamp=block.timestamp), block.raw
            for ordinal, (_, raw, timestamp) in enumerate(block.fragments, 1):
                yield step(f"{address}/{ordinal}", "incomplete_tool_input", "call",
                           f"tool input fragment {ordinal} · {block.name}", timestamp=timestamp), raw
        for ordinal, frame in enumerate(self._frames):
            verb: Verb = "other"
            title = f"incomplete stream record · {frame.kind}"
            if frame.kind == "citations_delta":
                verb, title = "web", "incomplete reply citation"
            elif frame.kind == "redacted_thinking":
                verb, title = "think", "reasoning withheld by claude"
            elif frame.kind.endswith("_tool_result"):
                verb, title = "call", f"incomplete tool result · {frame.kind.replace('_', ' ')}"
            yield step(f"/content/{frame.index}/raw/{ordinal}", "incomplete_stream_record", verb, title,
                       timestamp=frame.timestamp), frame.raw
        for ordinal, observed in enumerate(self._deltas, 1):
            reason = observed.delta.get("stop_reason")
            stopped = isinstance(reason, str) and bool(reason)
            title = f"model stopped · {reason.replace('_', ' ')}" if stopped else "model usage"
            counts = {
                label: count
                for key, label in (
                    ("input_tokens", "input tokens"),
                    ("output_tokens", "output tokens"),
                    ("cache_creation_input_tokens", "cache-creation input tokens"),
                    ("cache_read_input_tokens", "cache-read input tokens"),
                )
                if type(count := observed.usage.get(key)) is int and 0 <= count < 2**63
            }
            row = step(f"/model/{ordinal}", "incomplete_model_usage", "sys", title,
                       "\n".join(f"{label} · {count:,}" for label, count in counts.items()), observed.timestamp)
            row["step"]["state"] = "stopped" if stopped else "done"
            if "output tokens" in counts:
                row["step"]["count"] = {"value": counts["output tokens"], "unit": "output tokens"}
            yield row, observed.raw
