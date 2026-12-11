"""Read one authenticated aside's sealed first input from its private spool."""

from __future__ import annotations

import base64
import hashlib
import json
import os
from pathlib import Path
from typing import Any
from uuid import UUID

from ._input_attachments import FILE_LIMIT, FILE_TYPE, attachment_sizes_fit, valid_attachments
from ._question_files import context_file_source


def valid_context_request(request: dict[str, Any]) -> bool:
    reference = request.get("sealed_input")
    if not isinstance(reference, dict):
        return False
    try:
        aside = reference["asideId"]
        manifest = reference["manifest"]
        length = manifest["length"]
        digest = manifest["sha256"]
        return (
            isinstance(aside, str)
            and aside == str(UUID(aside))
            and manifest["actionId"] == request["action_id"]
            and aside != request["action_id"]
            and (
                request.get("sealed_context_files") is True and clipboard_files(manifest.get("files"))
                if "files" in manifest else "sealed_context_files" not in request
            )
            and type(length) is int
            and length > 0
            and isinstance(digest, str)
            and len(digest) == 64
            and all(c in "0123456789abcdef" for c in digest)
            and isinstance(model := reference["effectiveModel"], str)
            and 0 < len(model.encode()) <= 256
            and request.get("scope") == "child"
            and request.get("mode") == "direct"
            and not request.get("observed_root")
            and not request.get("editor_revision")
            and request.get("want_result") is True
        )
    except (KeyError, ValueError, TypeError):
        return False


def clipboard_files(parts: Any) -> bool:
    return (
        isinstance(parts, list)
        and bool(parts)
        and valid_attachments(parts)
        and attachment_sizes_fit(parts)
        and all(part["kind"] == "file" and part["mediaType"] == FILE_TYPE for part in parts)
        and sum(part["length"] for part in parts) <= FILE_LIMIT
    )


def load_context(results: Path, request: dict[str, Any], socket_name: str) -> str:
    reference = request["sealed_input"]
    aside = reference["asideId"]
    key = hashlib.sha256(f"skid.agent-session/2\x00{aside}".encode()).digest()[:16]
    if base64.urlsafe_b64encode(key).decode().rstrip("=") != socket_name:
        raise ValueError("sealed input belongs to another aside")
    manifest = reference["manifest"]
    root = results.parent / "review-passages"
    path = root / "staged" / aside / manifest["actionId"]
    with path.with_suffix(".json").open("rb") as stream:
        record = json.loads(stream.read(65536))
    if record.get("sealed") is not True or record.get("manifest") != manifest:
        raise ValueError("sealed input manifest changed")
    raw = path.with_suffix(".input").read_bytes()
    if len(raw) != manifest["length"] or hashlib.sha256(raw).hexdigest() != manifest["sha256"]:
        raise ValueError("sealed input bytes changed")
    text = raw.decode("utf-8")
    if not text.strip() or "\0" in text:
        raise ValueError("invalid sealed input")
    if "files" in manifest:
        if not clipboard_files(manifest["files"]) or record.get("sealedFiles") != len(manifest["files"]):
            raise ValueError("invalid sealed clipboard files")
        files = context_file_source(root, aside, manifest["actionId"])
        for index, part in enumerate(manifest["files"]):
            with (files / f"{index}.input").open("rb") as stream:
                if stream.seek(0, os.SEEK_END) != part["length"]:
                    raise ValueError("sealed clipboard length changed")
                stream.seek(0)
                if hashlib.file_digest(stream, "sha256").hexdigest() != part["sha256"]:
                    raise ValueError("sealed clipboard bytes changed")
    return text
