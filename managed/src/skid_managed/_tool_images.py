"""Raster bytes explicitly returned by a native tool, addressed at its calling item."""

from __future__ import annotations

import base64
import re
from typing import Any

from ._input_attachments import IMAGE_TYPES, image_header_type

MAX_BYTES = 10 * 1024 * 1024
MAX_BLOCKS = 8


class ToolImages(dict[str, Any]):
    def __init__(self, row: dict[str, Any], images: list[tuple[int, str, bytes]]) -> None:
        super().__init__(row)
        self.images = images


def _blocks(value: object) -> list:
    if isinstance(value, dict) and isinstance(value.get("content"), list):
        return value["content"]
    return value if isinstance(value, list) else [value]


def _image(part: object, *, dynamic: bool = False) -> tuple[str, object] | None:
    if not isinstance(part, dict):
        return None
    match part:
        case {"type": "image", "source": {"type": "base64", "media_type": str(mime)} as source}:
            data = source.get("data")
        case {"type": "image", "mimeType": str(mime)} if "source" not in part:
            data = part.get("data")
        case {"type": "inputImage", "imageUrl": str(url)} if dynamic:
            header, comma, data = url.partition(",")
            header = header.lower()
            if (
                not comma or not header.startswith("data:") or not header.endswith(";base64")
                or not re.fullmatch(r"[A-Za-z0-9+/=]+", data)
            ):
                return None
            mime = header[5:-7]
        case _:
            return None
    return (mime.lower(), data) if mime.lower() in IMAGE_TYPES else None


def images(
    content: object, fallback: object = None, *, dynamic: bool = False
) -> list[tuple[int, str, bytes]]:
    blocks = [_image(part, dynamic=dynamic) for part in _blocks(content)]
    if not any(blocks):
        blocks = [_image(part) for part in _blocks(fallback)]
    found = []
    for index, (mime, encoded) in enumerate(block for block in blocks if block is not None):
        if index == MAX_BLOCKS:
            break
        if not isinstance(encoded, str) or len(encoded) > ((MAX_BYTES + 2) // 3) * 4:
            continue
        try:
            raw = base64.b64decode(encoded, validate=True)
        except ValueError:
            continue
        if len(raw) <= MAX_BYTES and image_header_type(raw[:12]) == mime:
            found.append((index, mime, raw))
    return found


def without_image_data(value: object) -> object:
    """The ordinary Codex structured-result text must never carry the image body."""
    if isinstance(value, list):
        return [without_image_data(part) for part in value]
    if isinstance(value, dict):
        if _image(value) is not None:
            if isinstance(source := value.get("source"), dict):
                return {**value, "source": {k: v for k, v in source.items() if k != "data"}}
            return {k: v for k, v in value.items() if k != "data"}
        # Structured MCP results can nest a second typed copy anywhere in their metadata.
        return {key: without_image_data(part) for key, part in value.items()}
    return value


def claude_outputs(parts: object, structured: object = None) -> dict[str, object]:
    if not isinstance(parts, list):
        return {}
    results = [p for p in parts if isinstance(p, dict) and p.get("type") == "tool_result"]
    outputs = {}
    for p in results:
        call = p.get("tool_use_id")
        if not isinstance(call, str):
            continue
        if len(results) == 1 and any(_image(b) is not None for b in _blocks(structured)):
            outputs[call] = structured
        elif any(_image(b) is not None for b in _blocks(p.get("content"))):
            outputs[call] = p["content"]
    return outputs
