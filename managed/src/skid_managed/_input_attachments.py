"""Load and verify typed composer bytes staged by the execution gateway."""

from __future__ import annotations

import base64
import hashlib
import json
import re
from collections.abc import Callable, Iterable
from dataclasses import dataclass
from pathlib import Path
from typing import Any
from unicodedata import category
from uuid import UUID, uuid5

from ._protocol import SESSION_PROTOCOL
from ._question_files import extracted_path, named_file, prompt_files, with_window_context
from .errors import UnsupportedCapability

CAPABILITY = "review-attachments/2"
CODEX_ROOT_QUESTION_STEER = "steer.question.root"
IMAGE_TYPES = ("image/png", "image/jpeg", "image/gif", "image/webp")
ANTIGRAVITY_IMAGE = "image/png"
FILE_TYPE = "application/octet-stream"
# T3 v0.1.13, packages/shared/src/composerContextReferences.ts (MIT, LICENSE.t3).
ATTACHMENT_ONLY = (
    "[User attached one or more files without additional text. "
    "Respond using the conversation context and the attached files.]"
)
CLAUDE_TYPES = (*IMAGE_TYPES, "application/pdf")
_INLINE_MEDIA_LIMIT = 32 << 20
_IMAGE_LIMIT = 10 << 20
_IMAGES_TOTAL_LIMIT = 80 << 20
_FILE_LIMIT = 50 << 20
_ATTACHMENT_COUNT = 100


@dataclass(frozen=True)
class InputAttachment:
    kind: str
    media_type: str
    name: str
    sha256: str
    path: Path
    data: bytes | None


@dataclass(frozen=True)
class ComposedInput:
    text: str
    attachments: tuple[InputAttachment, ...]
    has_files: bool = False
    additional_context: dict[str, dict[str, str]] | None = None


type Input = str | ComposedInput
type PartDigest = tuple[str, str, str]


def input_digest(text: str, parts: Iterable[PartDigest] = ()) -> str:
    ordered = tuple(parts)
    data = (
        b"\xff" + json.dumps([text, ordered], ensure_ascii=False, separators=(",", ":")).encode()
        if ordered
        else text.encode()
    )
    return hashlib.sha256(data).hexdigest()


def composed_digest(prompt: Input) -> str:
    if isinstance(prompt, str):
        return input_digest(prompt)
    return input_digest(prompt.text, ((a.kind, a.media_type, a.sha256) for a in prompt.attachments))


def claude_steer_id(action: str, text: Input | None) -> str:
    """Bind Claude's native input UUID to the exact original images on a busy turn."""
    if isinstance(text, ComposedInput) and any(a.kind == "image" for a in text.attachments):
        return str(uuid5(UUID(action), "skid/claude/image-steer/" + composed_digest(text)))
    return action


def native_digest(
    content: object, attachment: Callable[[dict[str, Any]], PartDigest | None]
) -> str | None:
    if isinstance(content, str):
        return input_digest(content)
    if not isinstance(content, list) or not content:
        return None
    text = ""
    parts = []
    for index, part in enumerate(content):
        if not isinstance(part, dict):
            return None
        if index == 0 and part.get("type") == "text" and isinstance(part.get("text"), str):
            text = part["text"]
        elif fingerprint := attachment(part):
            parts.append(fingerprint)
        else:
            return None
    return input_digest(text, parts)


def claude_input_digest(
    content: object, original_images: tuple[PartDigest, ...] | None = None
) -> str | None:
    images = iter(original_images or ())

    def attachment(part: dict[str, Any]) -> PartDigest | None:
        match part:
            case {
                "type": str(kind),
                "source": {"type": "base64", "media_type": str(media), "data": str(data)},
            } if media in CLAUDE_TYPES and kind == (
                "document" if media == "application/pdf" else "image"
            ):
                if original_images is not None and kind == "image":
                    return next(images, None)
                return base64_part_digest(kind, media, data)
        return None

    result = native_digest(content, attachment)
    return result if next(images, None) is None else None


def image_header_type(header: bytes) -> str | None:
    if header.startswith(b"\x89PNG\r\n\x1a\n"):
        return "image/png"
    if header.startswith(b"\xff\xd8\xff"):
        return "image/jpeg"
    if header.startswith((b"GIF87a", b"GIF89a")):
        return "image/gif"
    if header.startswith(b"RIFF") and header[8:12] == b"WEBP":
        return "image/webp"
    return None


def original_image_digest(path: Path) -> PartDigest | None:
    try:
        if not path.is_file():
            return None
        with path.open("rb") as image:
            media = image_header_type(image.read(12))
            if media is None:
                return None
            image.seek(0)
            return "image", media, hashlib.file_digest(image, "sha256").hexdigest()
    except OSError:
        return None


def base64_part_digest(kind: str, media: str, data: str) -> PartDigest | None:
    try:
        value = base64.b64decode(data, validate=True)
    except ValueError:
        return None
    return (kind, media, hashlib.sha256(value).hexdigest()) if value else None


def attachment_grant(operation: str, media: str) -> str:
    return f"input.{operation}.{media.rsplit('/', 1)[-1]}"


def require_input(
    permits: Callable[[str], bool],
    operation: str,
    prompt: Input,
    *,
    reason: str = "control_unavailable",
) -> None:
    if isinstance(prompt, ComposedInput) and any(
        not permits(attachment_grant(operation, a.media_type)) for a in prompt.attachments
    ):
        raise UnsupportedCapability("attachments are unavailable for this operation", reason=reason)


def valid_attachment_request(request: dict[str, Any]) -> bool:
    attachments = request.get("attachments")
    if (
        request.get("session_protocol") != SESSION_PROTOCOL
        or request.get("scope") not in ("main", "note")
        or "sealed_input" in request
        or not isinstance(attachments, list)
        or not attachments
    ):
        return False
    for part in attachments:
        if not isinstance(part, dict) or part.keys() - {"window", "animated"} != {
            "kind",
            "mediaType",
            "name",
            "length",
            "sha256",
        }:
            return False
        if "animated" in part and (
            part["animated"] is not True or part["kind"] != "image"
            or part["mediaType"] not in ("image/gif", "image/png", "image/webp")
        ):
            return False
        if "window" in part:
            window = part["window"]
            if (
                part["kind"] != "image"
                or not isinstance(window, dict)
                or not window.keys() <= {"appName", "windowTitle"}
                or any(
                    not isinstance(value, str) or len(value) > (255 if key == "appName" else 1000)
                    or any(category(char) == "Cs" for char in value)
                    for key, value in window.items()
                )
            ):
                return False
        kind, media, name, length, digest = (
            part["kind"],
            part["mediaType"],
            part["name"],
            part["length"],
            part["sha256"],
        )
        if (
            not isinstance(name, str)
            or name in ("", ".", "..")
            or any(c in "/\\" or category(c) in ("Cc", "Cs") for c in name)
            or len(name.encode()) > 255
            or type(length) is not int
            or length <= 0
            or not isinstance(digest, str)
            or re.fullmatch(r"[0-9a-f]{64}", digest) is None
            or not isinstance(media, str)
            or not (
                kind == "image"
                and media in IMAGE_TYPES
                or kind == "document"
                and media == "application/pdf"
                and length <= _INLINE_MEDIA_LIMIT
                or kind == "file" and media == FILE_TYPE and length <= _FILE_LIMIT
            )
        ):
            return False
    return True


def attachment_sizes_fit(parts: list[dict[str, Any]]) -> bool:
    # Limits govern new admission. Previously admitted bytes retain their
    # original identity and are still subject to the native route at dispatch.
    if len(parts) > _ATTACHMENT_COUNT:
        return False
    images = [part["length"] for part in parts if part["kind"] == "image"]
    return max(images, default=0) <= _IMAGE_LIMIT and sum(images) <= _IMAGES_TOTAL_LIMIT


def load_composed_input(
    results: Path, request: dict[str, Any], socket_name: str, provider: str = ""
) -> ComposedInput:
    if (
        not valid_attachment_request(request)
        or re.fullmatch(r"[A-Za-z0-9_-]{22}", socket_name) is None
    ):
        raise ValueError("invalid attachment request")
    if provider.lower() == "codex" and any(part.get("animated") for part in request["attachments"]):
        raise UnsupportedCapability("Codex flattens this animation. Reattach as a file to keep every frame.")
    directory = (
        results.parent / "review-passages" / "attachments" / socket_name / request.get("upload_id", request["action_id"])
    )
    loaded = []
    inline_total = 0
    for index, descriptor in enumerate(request["attachments"]):
        with (directory / f"{index}.json").open("rb") as stream:
            record = json.loads(stream.read(65536))
        manifest = record.get("manifest", {})
        target = manifest.get("target", {})
        if (
            record.get("sealed") is not True
            or manifest.get("interactionId", "") != request.get("message_question", "")
            or manifest.get("attachment") != descriptor
            or manifest.get("epoch") != request["epoch"]
            or target.get("thread") != request["thread"]
        ):
            raise ValueError("staged attachment identity changed")
        staged_provider = target.get("foreground", {}).get("provider")
        if provider and staged_provider != provider:
            raise ValueError("staged attachment provider changed")
        kind, media, name, length, sha256 = (
            descriptor["kind"],
            descriptor["mediaType"],
            descriptor["name"],
            descriptor["length"],
            descriptor["sha256"],
        )
        path = directory / f"{index}.input"
        if path.stat().st_size != length:
            raise ValueError("staged attachment length changed")
        with path.open("rb") as stream:
            if kind == "file" or staged_provider == "Codex" and kind == "image":
                data = None
                digest = hashlib.file_digest(stream, "sha256").hexdigest()
            elif staged_provider == "Claude" or (
                staged_provider == "Antigravity" and kind == "image"
                and media == ANTIGRAVITY_IMAGE and not descriptor.get("animated")
            ):
                inline_total += length
                if inline_total > _INLINE_MEDIA_LIMIT:
                    raise ValueError("staged media exceeds inline transport limit")
                data = stream.read(length + 1)
                if len(data) != length:
                    raise ValueError("staged attachment length changed")
                digest = hashlib.sha256(data).hexdigest()
            else:
                raise ValueError("unsupported staged media")
        if digest != sha256:
            raise ValueError("staged attachment digest changed")
        if kind != "file":
            loaded.append(InputAttachment(kind, media, name, sha256, path, data))
    text = provider_text(results, socket_name, request)
    return ComposedInput(text, tuple(loaded), has_files=len(loaded) < len(request["attachments"]))


def provider_text(results: Path, socket_name: str, request: dict[str, Any]) -> str:
    root = results.parent / "review-passages"
    action = request["action_id"]
    staged = root / "attachments" / socket_name / request.get("upload_id", action)
    destination = root / "question-files" / request["thread"] / action
    text = request.get("brief", "")
    for index, part in prompt_files(request):
        path = destination / named_file(index, part["name"])
        saved = json.dumps(str(path), ensure_ascii=False)
        label = json.dumps(part["name"], ensure_ascii=False)
        extra = ""
        if (staged / f"{index}.text").is_file():
            sidecar = json.dumps(str(extracted_path(path)), ensure_ascii=False)
            extra = f" (text extracted to: {sidecar})"
        text = f"{text or ATTACHMENT_ONLY}\n\n[Attached file {label} is saved at: {saved}{extra}]"
    return with_window_context(text, request.get("attachments", []))
