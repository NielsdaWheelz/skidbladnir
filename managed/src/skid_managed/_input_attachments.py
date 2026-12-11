"""Load and verify typed composer bytes staged by the execution gateway."""

from __future__ import annotations

import base64
import hashlib
import json
import re
import shutil
from collections.abc import Callable, Iterable
from dataclasses import dataclass
from pathlib import Path
from typing import Any
from uuid import UUID, uuid5

from ._protocol import SESSION_PROTOCOL
from ._question_files import (
    extracted_path,
    link_file,
    named_file,
    prompt_files,
    prompt_file_source,
    with_window_context,
)
from ._requests import (
    FILE_LIMIT,
    IMAGE_LIMIT,
    IMAGES_TOTAL_LIMIT,
    AttachmentQuestion,
    CapturedWindow,
    ChoiceAnswer,
    FieldsAnswer,
    MessageQuestionFile,
    QuestionFile,
    RequestFile,
    ReviewAttachment,
    StagedRequestFiles,
    TextAnswer,
    _Misfit,
    attachment_name_and_digest,
    encode,
)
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
    return valid_attachments(attachments)


def valid_attachments(attachments: list[Any]) -> bool:
    for part in attachments:
        if not isinstance(part, dict) or part.keys() - {"window", "animated"} != {
            "kind",
            "mediaType",
            "name",
            "length",
            "sha256",
        }:
            return False
        if "animated" in part and part["animated"] is not True:
            return False
        window = CapturedWindow()
        if "window" in part:
            raw = part["window"]
            if (
                part["kind"] != "image" or not isinstance(raw, dict)
                or not raw.keys() <= {"appName", "windowTitle"}
                or not all(isinstance(value, str) for value in raw.values())
            ):
                return False
            window = CapturedWindow(raw.get("appName", ""), raw.get("windowTitle", ""))
        kind, media, name, length, digest = (part[key] for key in ("kind", "mediaType", "name", "length", "sha256"))
        if (
            not all(isinstance(value, str) for value in (kind, media, name, digest))
            or type(length) is not int
            or not attachment_name_and_digest(ReviewAttachment(
                kind, media, name, length, digest, window, part.get("animated", False),
            ))
            or not (
                kind == "image" and media in IMAGE_TYPES
                or kind == "document" and media == "application/pdf" and length <= _INLINE_MEDIA_LIMIT
                or kind == "file" and media == FILE_TYPE and length <= FILE_LIMIT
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
    return max(images, default=0) <= IMAGE_LIMIT and sum(images) <= IMAGES_TOTAL_LIMIT


def request_files(
    results: Path, socket_name: str, thread: str, handle: str, action: str, answer: FieldsAnswer,
) -> StagedRequestFiles | _Misfit | None:
    """Retain the gateway's sealed bytes in wire index order."""
    fields = {
        ident: value.attachments
        for ident, value in sorted(answer.values.items())
        if isinstance(value, ChoiceAnswer | TextAnswer) and value.attachments
    }
    if not fields:
        return None
    root = results.parent / "review-passages"
    source = root / "attachments" / socket_name / action
    destination = root / "question-files" / thread / action
    destination.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    destination.mkdir(mode=0o700)
    linked: dict[str, tuple[QuestionFile, ...]] = {}
    index = 0
    keep = False
    try:
        for field, attachments in fields.items():
            question = json.loads(encode(AttachmentQuestion(RequestFile(handle, field))))
            files: list[QuestionFile] = []
            for attachment in attachments:
                try:
                    with (source / f"{index}.json").open("rb") as stream:
                        record = json.loads(stream.read(65536))
                    if not isinstance(record, dict) or record.get("sealed") is not True:
                        return _Misfit(field)
                    manifest = record.get("manifest")
                    descriptor = json.loads(encode(attachment))
                    if (
                        not isinstance(manifest, dict) or manifest.get("interactionId")
                        or not isinstance(target := manifest.get("target"), dict) or target.get("thread") != thread
                        or manifest.get("question") != question or manifest.get("attachment") != descriptor
                    ):
                        return _Misfit(field)
                    path = destination / named_file(index, attachment.name)
                    files.append(QuestionFile(attachment, path, link_file(source, index, path, attachment.length)))
                except (FileNotFoundError, ValueError, RecursionError):
                    return _Misfit(field)
                index += 1
            linked[field] = tuple(files)
            if len(files) > 1:
                # Codex may shorten the native result before the model sees the middle files.
                _attachment_index(files[0]).write_text(
                    _attachment_lines(files) + "\n", encoding="utf-8",
                )
        keep = True
        return StagedRequestFiles(destination, linked)
    finally:
        if not keep:
            shutil.rmtree(destination)


def _attachment_lines(files: Iterable[QuestionFile]) -> str:
    lines = []
    for file in files:
        attachment = file.attachment
        name = json.dumps(attachment.name, ensure_ascii=False)
        path = json.dumps(str(file.path), ensure_ascii=False)
        line = f"Attached {attachment.kind} {name}: {path}"
        if file.extracted:
            sidecar = json.dumps(str(extracted_path(file.path)), ensure_ascii=False)
            line += f" (text extracted to: {sidecar})"
        lines.append(line)
    return "\n".join(lines)


def _attachment_index(first: QuestionFile) -> Path:
    return first.path.parent.with_suffix(".attachments.txt")


def file_lines(files: tuple[QuestionFile, ...]) -> str:
    """Render the retained paths for one field's native answer."""
    text = _attachment_lines(files)
    if len(files) > 1:
        index = json.dumps(str(_attachment_index(files[0])), ensure_ascii=False)
        text = f"All attached files: {index}\n\n{text}"
    return with_window_context(text, [json.loads(encode(file.attachment)) for file in files])


def load_composed_input(
    results: Path, request: dict[str, Any], socket_name: str, provider: str = "",
    *, migrate_private: Callable[[Path, bytes], bool] | None = None,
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
    ident = request.get("message_question")
    question = json.loads(encode(AttachmentQuestion(MessageQuestionFile(ident)))) if ident else None
    loaded = []
    inline_total = 0
    for index, descriptor in enumerate(request["attachments"]):
        manifest_path = directory / f"{index}.json"
        with manifest_path.open("rb") as stream:
            record = json.loads(stream.read(65536))
        manifest = record.get("manifest", {})
        target = manifest.get("target", {})
        # Only a stored journal entry proves this retired private upload's group.
        legacy = (
            migrate_private is not None and ident and manifest.get("interactionId") == ident
            and "question" not in manifest
        )
        if (
            record.get("sealed") is not True
            or not legacy and ("interactionId" in manifest or manifest.get("question") != question)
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
        if legacy and migrate_private is not None:
            del manifest["interactionId"]
            manifest["question"] = question
            migrate_private(manifest_path, json.dumps(record, ensure_ascii=False).encode())
        if kind != "file":
            loaded.append(InputAttachment(kind, media, name, sha256, path, data))
    text = provider_text(results, socket_name, request)
    return ComposedInput(text, tuple(loaded), has_files=len(loaded) < len(request["attachments"]))


def provider_text(results: Path, socket_name: str, request: dict[str, Any]) -> str:
    root = results.parent / "review-passages"
    action = request["action_id"]
    staged = prompt_file_source(root, socket_name, request)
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
