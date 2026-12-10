"""Managed request wire documents and the writer that owns their actions."""

from __future__ import annotations

import asyncio
import fcntl
import hashlib
import json
import logging
import os
import re
import shutil
from collections.abc import AsyncIterator, Callable, Mapping
from contextlib import ExitStack, asynccontextmanager
from dataclasses import MISSING, dataclass, fields, is_dataclass, replace
from dataclasses import field as default_field
from functools import cache
from itertools import pairwise
from pathlib import Path
from types import UnionType
from typing import (
    ClassVar,
    Literal,
    TypeAliasType,
    assert_never,
    cast,
    get_args,
    get_origin,
    get_type_hints,
)
from unicodedata import category
from uuid import uuid4

REQUESTS_CAPABILITY: Literal["requests/1"] = "requests/1"
REQUEST_LIMIT = 256 << 10
REQUESTS_LIMIT = 512 << 10
RECEIPT_LIMIT = 16 << 10  # Reader bound for a RequestReply, including its escaped winner label.
LINE_LIMIT = 1 << 10
CHOICE_LABEL_LIMIT = 4 << 10
NAME_LIMIT = 256
REVIEW_TEXT_LIMIT = 32 << 10
QUESTION_ATTACHMENT_COUNT = 100
IMAGE_LIMIT = 10 << 20
FILE_LIMIT = 50 << 20
IMAGES_TOTAL_LIMIT = 80 << 20
REQUEST_CALL_LIMIT = (
    6 * (REVIEW_TEXT_LIMIT + QUESTION_ATTACHMENT_COUNT * (255 + 255 + 128))
    + 12 * QUESTION_ATTACHMENT_COUNT * (255 + 1000)
    + (64 << 10) + (2 << 10)
)

type RequestKind = Literal["approval", "question"]
type OptionKind = Literal["allow_once", "allow_always", "reject_once", "reject_always", "stop", "other"]
type ReceiptState = Literal["recorded", "writing", "responded", "closed", "unknown", "refused", "void"]
type ReceiptReason = Literal["", "settled", "withdrawn", "ended", "invalid"]
type CallErrorState = Literal["invalid", "reused"]


class RawJSON(str):
    """A canonical JSON object retained as provider data."""


class _Number(str):
    """A JSON number in its source spelling."""


class _Variant:
    __slots__ = ()
    kind: ClassVar[str]


class _Tagged(_Variant):
    __slots__ = ()


@dataclass(frozen=True, slots=True)
class Requester:
    work: str
    label: str


@dataclass(frozen=True, slots=True)
class Display:
    summary: str
    context: str
    preview: tuple[str, ...] = ()
    details: str = default_field(kw_only=True)


@dataclass(frozen=True, slots=True)
class Option:
    id: str
    kind: OptionKind
    label: str
    note: bool


@dataclass(frozen=True, slots=True)
class PermissionPath:
    kind: Literal["path", "glob", "special"]
    path: str
    access: Literal["read", "write", "deny"]


@dataclass(frozen=True, slots=True)
class Permissions:
    paths: tuple[PermissionPath, ...] = ()
    network: bool = default_field(kw_only=True)


@dataclass(frozen=True, slots=True)
class CommandOperation(_Tagged):
    kind = "command"
    text: str
    cwd: str = ""
    reason: str = ""
    permissions: Permissions | None = None
    omitted: int = 0


@dataclass(frozen=True, slots=True)
class StdinOperation(_Tagged):
    kind = "stdin"
    target: str
    text: str
    permissions: Permissions | None = None
    omitted: int = 0


@dataclass(frozen=True, slots=True)
class NetworkOperation(_Tagged):
    kind = "network"
    host: str
    protocol: str
    command: str = ""


@dataclass(frozen=True, slots=True)
class PermissionsOperation(_Tagged):
    kind = "permissions"
    paths: tuple[PermissionPath, ...] = ()
    network: bool = default_field(kw_only=True)
    cwd: str = ""
    reason: str = ""


@dataclass(frozen=True, slots=True)
class FileChange:
    path: str
    from_path: str = ""
    change: Literal["create", "edit", "delete"] = default_field(kw_only=True)
    added: int = default_field(kw_only=True)
    removed: int = default_field(kw_only=True)
    diff: str = default_field(kw_only=True)
    omitted: int = 0


@dataclass(frozen=True, slots=True)
class FilesOperation(_Tagged):
    kind = "files"
    changes: tuple[FileChange, ...]
    reason: str = ""
    grant_root: str = ""


@dataclass(frozen=True, slots=True)
class ToolOperation(_Tagged):
    kind = "tool"
    name: str
    input: RawJSON | None = None
    omitted: int = 0


@dataclass(frozen=True, slots=True)
class MCPToolOperation(_Tagged):
    kind = "mcp_tool"
    server: str
    tool: str
    input: RawJSON | None = None
    omitted: int = 0


@dataclass(frozen=True, slots=True)
class PlanOperation(_Tagged):
    kind = "plan"
    markdown: str
    omitted: int = 0


@dataclass(frozen=True, slots=True)
class URLOperation(_Tagged):
    kind = "url"
    server: str
    url: str


@dataclass(frozen=True, slots=True)
class UnknownOperation(_Tagged):
    kind = "unknown"
    method: str
    text: str
    omitted: int = 0


type Operation = (
    CommandOperation | StdinOperation | NetworkOperation | PermissionsOperation | FilesOperation
    | ToolOperation | MCPToolOperation | PlanOperation | URLOperation | UnknownOperation
)


@dataclass(frozen=True, slots=True)
class Approval(_Variant):
    kind: ClassVar[Literal["approval"]] = "approval"
    operation: Operation
    options: tuple[Option, ...]


@dataclass(frozen=True, slots=True)
class Choice:
    id: str
    label: str
    description: str = ""


@dataclass(frozen=True, slots=True)
class ChoiceField(_Variant):
    kind = "choice"
    choices: tuple[Choice, ...]
    multi: bool
    other: bool
    secret: bool
    note: bool
    attachments: bool


@dataclass(frozen=True, slots=True)
class TextField(_Variant):
    kind = "text"
    secret: bool
    attachments: bool


@dataclass(frozen=True, slots=True)
class NumberField(_Variant):
    kind = "number"
    integer: bool


@dataclass(frozen=True, slots=True)
class BooleanField(_Variant):
    kind = "boolean"


@dataclass(frozen=True, slots=True)
class Field:
    id: str
    prompt: str
    required: bool
    body: ChoiceField | TextField | NumberField | BooleanField
    default: FieldAnswer | None = None


@dataclass(frozen=True, slots=True)
class Question(_Variant):
    kind: ClassVar[Literal["question"]] = "question"
    fields: tuple[Field, ...]
    exits: tuple[Option, ...] = ()


@dataclass(frozen=True, slots=True)
class Request:
    handle: str
    requester: Requester
    display: Display
    body: Approval | Question

    @property
    def kind(self) -> RequestKind:
        return self.body.kind


@dataclass(frozen=True, slots=True)
class CapturedWindow:
    app_name: str = ""
    window_title: str = ""


@dataclass(frozen=True, slots=True)
class ReviewAttachment:
    kind: str
    media_type: str
    name: str
    length: int
    sha256: str
    window: CapturedWindow = CapturedWindow()
    animated: bool = False


@dataclass(frozen=True, slots=True)
class OptionAnswer(_Variant):
    kind = "option"
    id: str
    note: str = ""


@dataclass(frozen=True, slots=True)
class ChoiceAnswer(_Tagged):
    kind = "choice"
    chosen: tuple[str, ...] = ()
    other: str = ""
    note: str = ""
    attachments: tuple[ReviewAttachment, ...] = ()


@dataclass(frozen=True, slots=True)
class TextAnswer(_Tagged):
    kind = "text"
    value: str
    attachments: tuple[ReviewAttachment, ...] = ()


@dataclass(frozen=True, slots=True)
class NumberAnswer(_Tagged):
    kind = "number"
    value: str


@dataclass(frozen=True, slots=True)
class BooleanAnswer(_Tagged):
    kind = "boolean"
    value: bool


type FieldAnswer = ChoiceAnswer | TextAnswer | NumberAnswer | BooleanAnswer


@dataclass(frozen=True, slots=True)
class FieldsAnswer(_Variant):
    kind = "fields"
    values: dict[str, FieldAnswer]


@dataclass(frozen=True, slots=True)
class Answer:
    handle: str
    action: str
    body: OptionAnswer | FieldsAnswer


@dataclass(frozen=True, slots=True)
class ReviewActor:
    kind: Literal["owner", "author", "agent", "child", "harness"]
    name: str = ""
    device: str = ""


@dataclass(frozen=True, slots=True)
class WinnerOption:
    id: str
    kind: OptionKind
    label: str


@dataclass(frozen=True, slots=True)
class Winner:
    action: str
    actor: ReviewActor
    option: WinnerOption | None = None


@dataclass(frozen=True, slots=True)
class Receipt(_Variant):
    kind = "receipt"
    action: str
    handle: str
    state: ReceiptState
    reason: ReceiptReason = ""
    field: str = ""
    winner: Winner | None = None
    actor: ReviewActor = default_field(kw_only=True)


@dataclass(frozen=True, slots=True)
class RequestJournalEntry:
    receipt: Receipt
    answer: str = ""


@dataclass(frozen=True, slots=True)
class RequestAnswerCall:
    op: Literal["request-answer"]
    answer: Answer
    actor: ReviewActor


@dataclass(frozen=True, slots=True)
class RequestObserveCall:
    op: Literal["request-observe"]
    handle: str
    action: str
    actor: ReviewActor


@dataclass(frozen=True, slots=True)
class RequestCallError(_Variant):
    kind = "error"
    state: CallErrorState


@dataclass(frozen=True, slots=True)
class RequestReply:
    body: Receipt | RequestCallError


@dataclass(frozen=True, slots=True)
class PendingRequest:
    handle: str
    kind: RequestKind
    summary: str
    requester: str


@dataclass(frozen=True, slots=True)
class RequestFile(_Variant):
    kind = "request"
    handle: str
    field: str


@dataclass(frozen=True, slots=True)
class MessageQuestionFile(_Variant):
    kind = "message_question"
    id: str


@dataclass(frozen=True, slots=True)
class AttachmentQuestion:
    body: RequestFile | MessageQuestionFile


@dataclass(frozen=True, slots=True)
class ReviewQuestionField:
    ordinal: int
    question: str
    choices: tuple[str, ...] = ()
    allows_attachments: bool = False


@dataclass(frozen=True, slots=True)
class ReviewQuestionAnswer:
    ordinal: int
    values: tuple[str, ...]
    attachments: tuple[ReviewAttachment, ...] = ()


@dataclass(frozen=True, slots=True)
class MessageQuestion:
    id: str
    work_id: str
    message: str
    fields: tuple[ReviewQuestionField, ...]
    allows_attachments: bool = False
    status: Literal["", "sent", "superseded", "removed", "claimed", "queued", "dismissed", "refused", "unknown"] = ""
    answers: tuple[ReviewQuestionAnswer, ...] = ()
    answer_root: str = ""
    reason: str = ""


@dataclass(frozen=True, slots=True)
class Awaiting:
    requests: tuple[Request, ...] = ()
    message_questions: tuple[MessageQuestion, ...] = ()
    unshown: int = 0


@cache
def _members(cls: type) -> dict[str, tuple[str, object, object]]:
    hints = get_type_hints(cls)
    members = {}
    for member in fields(cls):
        name = member.name
        if name == "from_path":
            key = "from"
        else:
            head, *tail = name.split("_")
            key = head + "".join(word.capitalize() for word in tail)
        members[key] = name, hints[name], member.default
    return members


def _parse(data: bytes | str, *, producer: bool = False) -> object:
    def object_pairs(pairs: list[tuple[str, object]]) -> dict[str, object]:
        result = {_replace_surrogates(key): part for key, part in pairs} if producer else dict(pairs)
        if len(result) != len(pairs):
            raise ValueError("duplicate request member")
        return result

    def bad_constant(_: str) -> None:
        raise ValueError("non-finite request number")

    def check(value: object, depth: int) -> object:
        if depth > 64:
            raise ValueError("request nesting exceeds 64 levels")
        if isinstance(value, str):
            if producer and type(value) is str:
                return _replace_surrogates(value)
            value.encode()
        elif isinstance(value, dict):
            for key, part in value.items():
                key.encode()
                value[key] = check(part, depth + 1)
        elif isinstance(value, list):
            for index, part in enumerate(value):
                value[index] = check(part, depth + 1)
        return value

    try:
        value = json.loads(
            data.decode() if isinstance(data, bytes) else data,
            object_pairs_hook=object_pairs, parse_int=_Number, parse_float=_Number,
            parse_constant=bad_constant,
        )
        return check(value, 0)
    except RecursionError as error:
        raise ValueError("request nesting exceeds 64 levels") from error


def _convert_variant(annotation: object, value: dict[str, object]) -> _Variant:
    variants = {variant.kind: variant for variant in get_args(annotation)}
    kind = value.get("kind")
    if type(kind) is not str or kind not in variants or value.keys() - variants.keys() - {"kind"}:
        raise ValueError("invalid request variant")
    if any(key != kind and value.get(key) is not None for key in variants):
        raise ValueError("extra request payload")
    payload = value.get(kind)
    cls = variants[kind]
    if not isinstance(payload, dict):
        raise ValueError("missing request payload")
    if cls is FieldsAnswer:
        return FieldsAnswer(cast(dict[str, FieldAnswer], _convert(dict[str, FieldAnswer], payload)))
    return cast(_Variant, _convert(cls, payload))


def _convert(cls: object, value: object) -> object:
    if isinstance(cls, TypeAliasType):
        cls = cls.__value__
    origin, args = get_origin(cls), get_args(cls)
    if origin is UnionType and len(args) == 2 and args[-1] is type(None):
        return None if value is None else _convert(args[0], value)
    if origin is UnionType and isinstance(value, dict):
        return _convert_variant(cls, value)
    if origin is Literal and type(value) is str and value in args:
        return value
    if cls is str and type(value) is str or cls is bool and type(value) is bool:
        return value
    if cls is int and isinstance(value, _Number) and re.fullmatch(r"-?[0-9]{1,19}", value):
        integer = int(value)
        if -(1 << 63) <= integer < 1 << 63:
            return integer
    if cls is RawJSON and isinstance(value, dict):
        return RawJSON(_json(value))
    if origin is tuple and isinstance(value, list):
        return tuple(_convert(args[0], part) for part in value)
    if origin is dict and isinstance(value, dict):
        return {key: _convert(args[1], part) for key, part in value.items()}
    if isinstance(cls, type) and is_dataclass(cls) and isinstance(value, dict):
        members = _members(cls)
        arguments = {}
        if "body" in members:
            _, annotation, _ = members["body"]
            keys = {"kind", *(variant.kind for variant in get_args(annotation))}
            arguments["body"] = _convert_variant(annotation, {key: value[key] for key in keys & value.keys()})
            value = {key: part for key, part in value.items() if key not in keys}
        if value.keys() <= members.keys() - arguments.keys():
            for key, (name, annotation, default) in members.items():
                if name in arguments:
                    continue
                if (part := value.get(key)) is not None:
                    arguments[name] = _convert(annotation, part)
                elif default is MISSING:
                    raise ValueError(f"missing request member {key}")
            return cls(**arguments)
    raise ValueError("invalid request document")


type Incoming = RequestAnswerCall | RequestObserveCall | RequestJournalEntry | MessageQuestion


def decode[T: Incoming](cls: type[T], data: bytes) -> T:
    value = _convert(cls, _parse(data))
    if not isinstance(value, cls) or not _valid_document(value):
        raise ValueError("invalid request document")
    return value


def _tagged(value: _Variant) -> str:
    tag = _json(value.kind)
    payload = _json(value.values if isinstance(value, FieldsAnswer) else value, payload=True)
    return '"kind":' + tag + "," + tag + ":" + payload


def _json(value: object, *, payload: bool = False) -> str:
    if isinstance(value, RawJSON | _Number):
        return value
    if isinstance(value, _Tagged) and not payload:
        return "{" + _tagged(value) + "}"
    if is_dataclass(value) and not isinstance(value, type):
        return "{" + ",".join(
            _tagged(part) if name == "body" else _json(key) + ":" + _json(part)
            for key, (name, _, default) in _members(type(value)).items()
            if (part := getattr(value, name)) != default
        ) + "}"
    if isinstance(value, Mapping):
        return "{" + ",".join(_json(key) + ":" + _json(value[key]) for key in sorted(value)) + "}"
    if isinstance(value, tuple | list):
        return "[" + ",".join(_json(part) for part in value) + "]"
    if isinstance(value, str):
        value = _replace_surrogates(value)
        return json.dumps(value, ensure_ascii=False).replace("\u2028", r"\u2028").replace("\u2029", r"\u2029")
    return json.dumps(value, allow_nan=False, separators=(",", ":"))


def encode(value: object) -> bytes:
    match value:
        case RequestJournalEntry() if not _valid_document(value):
            raise AssertionError("invalid request journal entry")
        case RequestReply(body=Receipt() as receipt) if not valid_receipt(receipt):
            raise AssertionError("invalid request reply receipt")
    return _json(value).encode()


def _replace_surrogates(value: str) -> str:
    if re.search(r"[\ud800-\udfff]", value):
        return value.encode("utf-16-le", "surrogatepass").decode("utf-16-le", "replace")
    return value


def _normalize_request_strings[T](value: T) -> T:
    if isinstance(value, RawJSON):
        return cast(T, RawJSON(_json(_parse(value, producer=True))))
    if isinstance(value, str):
        return cast(T, _replace_surrogates(value))
    if isinstance(value, tuple):
        return cast(T, tuple(_normalize_request_strings(item) for item in value))
    if is_dataclass(value) and not isinstance(value, type):
        return cast(T, replace(value, **{
            field.name: _normalize_request_strings(getattr(value, field.name)) for field in fields(value)
        }))
    return value


def single_line(value: str) -> str:
    return "".join(" " if category(char) in ("Cc", "Cf", "Zl", "Zp") else char for char in value)


def request_name(value: str) -> str:
    value = single_line(_replace_surrogates(value))
    data = value.encode()
    return value if len(data) <= NAME_LIMIT else data[:NAME_LIMIT - 3].decode(errors="ignore") + "…"


def _line(value: str, limit: int) -> bool:
    return len(value.encode()) <= limit and value == single_line(value)


def _text(value: str) -> bool:
    return len(value.encode()) <= REQUEST_LIMIT and all(
        char in "\n\t" or category(char) not in ("Cc", "Cf", "Zl", "Zp") for char in value
    )


def _name(value: str) -> bool:
    return bool(value) and _line(value, NAME_LIMIT)


def _data(value: str) -> bool:
    return "\0" not in value and len(value.encode()) <= REVIEW_TEXT_LIMIT


def _uuid(value: str) -> bool:
    return re.fullmatch(r"[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}", value) is not None


def _sha256(value: str) -> bool:
    return re.fullmatch(r"[a-f0-9]{64}", value) is not None


def valid_request_id(value: str) -> bool:
    return re.fullmatch(r"[A-Za-z0-9_.-]{1,64}", value) is not None


def _permissions(value: Permissions | PermissionsOperation) -> bool:
    return bool(value.paths or value.network) and all(
        item.path and item.kind in ("path", "glob", "special") and item.access in ("read", "write", "deny")
        for item in value.paths
    )


def _valid_input(value: RawJSON | None, omitted: int) -> bool:
    if value is None:
        return omitted >= 0
    try:
        data = _parse(value)
        return isinstance(data, dict) and omitted == 0 and _json(data) == value
    except ValueError:
        return False


def _valid_operation(value: Operation) -> bool:
    match value:
        case CommandOperation(text=text, permissions=permissions, omitted=omitted):
            return bool(text) and omitted >= 0 and (permissions is None or _permissions(permissions))
        case StdinOperation(target=target, permissions=permissions, omitted=omitted):
            return bool(target) and omitted >= 0 and (permissions is None or _permissions(permissions))
        case NetworkOperation(host=host, protocol=protocol):
            return bool(host and protocol)
        case PermissionsOperation():
            return _permissions(value)
        case FilesOperation(changes=changes):
            return bool(changes) and all(
                change.path and min(change.added, change.removed, change.omitted) >= 0 and (
                    change.change == "edit" and change.from_path != change.path
                    or change.change in ("create", "delete") and not change.from_path
                )
                for change in changes
            )
        case ToolOperation(name=name, input=raw, omitted=omitted):
            return bool(name) and _valid_input(raw, omitted)
        case MCPToolOperation(server=server, tool=tool, input=raw, omitted=omitted):
            return bool(server and tool) and _valid_input(raw, omitted)
        case PlanOperation(markdown=markdown, omitted=omitted):
            return bool(markdown) and omitted >= 0
        case URLOperation(server=server, url=url):
            return bool(server) and _line(url, REQUEST_LIMIT) and (
                re.match(r"https?://[^/?#]+", url, re.ASCII | re.IGNORECASE) is not None
            )
        case UnknownOperation(method=method, omitted=omitted):
            return bool(method) and omitted >= 0
        case other:
            assert_never(other)


def _valid_options(options: tuple[Option, ...]) -> bool:
    return len({option.id for option in options}) == len(options) and all(
        valid_request_id(option.id) and option.kind in get_args(OptionKind.__value__)
        and bool(option.label) and _line(option.label, CHOICE_LABEL_LIMIT) for option in options
    )


def _valid_field(value: Field) -> bool:
    if not valid_request_id(value.id) or not value.prompt or not _text(value.prompt):
        return False
    if (initial := value.default) is not None and (
        not _valid_field_value(initial) or not _matches_field(value, initial)
        or isinstance(initial, ChoiceAnswer) and (initial.note or initial.attachments)
        or isinstance(initial, TextAnswer) and initial.attachments
    ):
        return False
    match value.body:
        case ChoiceField() as choice:
            return (
                bool(choice.choices) and (not choice.secret or choice.other)
                and len({item.id for item in choice.choices}) == len(choice.choices)
                and all(valid_request_id(item.id) and item.label and _line(item.label, CHOICE_LABEL_LIMIT) and _text(item.description)
                        for item in choice.choices)
            )
        case TextField() | NumberField() | BooleanField():
            return True
        case other:
            assert_never(other)


def _valid_approval(value: Approval) -> bool:
    leading = ("allow_once", "reject_once", "stop")
    return (
        _valid_operation(value.operation) and bool(value.options) and _valid_options(value.options)
        and (value.options[0].kind in leading or all(option.kind not in leading for option in value.options))
    )


def _valid_question(value: Question) -> bool:
    return (
        bool(value.fields) and len({item.id for item in value.fields}) == len(value.fields)
        and all(map(_valid_field, value.fields)) and _valid_options(value.exits)
        and all(option.kind not in ("allow_once", "allow_always") for option in value.exits)
    )


def valid_request(value: Request) -> bool:
    display = value.display
    if not (
        _uuid(value.handle) and _name(value.requester.label) and _line(value.requester.work, NAME_LIMIT)
        and display.summary and _line(display.summary, LINE_LIMIT) and _line(display.context, LINE_LIMIT)
        and len(display.preview) <= 3 and all(row and _line(row, LINE_LIMIT) for row in display.preview)
        and _text(display.details)
    ):
        return False
    match value.body:
        case Approval() as approval:
            return _valid_approval(approval)
        case Question() as question:
            return _valid_question(question)
        case other:
            assert_never(other)


def attachment_name_and_digest(value: ReviewAttachment) -> bool:
    window = value.window
    return bool(
        (not value.animated or value.kind == "image" and value.media_type in ("image/gif", "image/png", "image/webp"))
        and (
            not (window.app_name or window.window_title)
            or value.kind == "image" and len(window.app_name) <= 255 and len(window.window_title) <= 1000
            and all(category(char) != "Cs" for char in window.app_name + window.window_title)
        )
        and value.name and value.name not in (".", "..")
        and all(char not in "/\\" and category(char) not in ("Cc", "Cs") for char in value.name)
        and len(value.name.encode()) <= 255
        and value.length > 0 and _sha256(value.sha256)
    )


def valid_question_file(value: ReviewAttachment) -> bool:
    return (
        attachment_name_and_digest(value)
        and 0 < len(value.media_type.encode()) <= 255
        and all(category(char) != "Cc" for char in value.media_type)
        and (
            value.kind == "image" and value.length <= IMAGE_LIMIT if value.media_type.startswith("image/")
            else value.kind == "file" and value.length <= FILE_LIMIT
        )
    )


def _valid_field_value(value: FieldAnswer) -> bool:
    match value:
        case ChoiceAnswer(chosen, other, note, attachments):
            return (
                (chosen or other or not (note or attachments))
                and _data(other) and _data(note) and all(map(valid_request_id, chosen))
                and all(left < right for left, right in pairwise(chosen))
                and all(map(valid_question_file, attachments))
            )
        case TextAnswer(text, attachments):
            return _data(text) and all(map(valid_question_file, attachments))
        case NumberAnswer(number):
            return len(number) <= 64 and bool(re.fullmatch(r"-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?", number))
        case BooleanAnswer():
            return True
        case other:
            assert_never(other)


def valid_answer(value: Answer) -> bool:
    if not _uuid(value.handle) or not _uuid(value.action):
        return False
    if isinstance(value.body, OptionAnswer):
        return valid_request_id(value.body.id) and _data(value.body.note)
    text = count = images = 0
    for ident, item in value.body.values.items():
        if not valid_request_id(ident) or not _valid_field_value(item):
            return False
        match item:
            case ChoiceAnswer(_, other, note, attachments):
                text += len(other.encode()) + len(note.encode())
            case TextAnswer(part, attachments):
                text += len(part.encode())
            case NumberAnswer() | BooleanAnswer():
                continue
            case other:
                assert_never(other)
        count += len(attachments)
        images += sum(attachment.length for attachment in attachments if attachment.kind == "image")
    return text <= REVIEW_TEXT_LIMIT and count <= QUESTION_ATTACHMENT_COUNT and images <= IMAGES_TOTAL_LIMIT


def answer_digest(answer: Answer) -> str:
    match answer.body:
        case OptionAnswer() as option:
            body: OptionAnswer | FieldsAnswer = replace(option, note="")
        case FieldsAnswer(values):
            fields: dict[str, FieldAnswer] = {}
            for ident, item in values.items():
                match item:
                    case ChoiceAnswer():
                        fields[ident] = replace(item, note="", other="")
                    case TextAnswer():
                        fields[ident] = replace(item, value="")
                    case NumberAnswer() | BooleanAnswer():
                        fields[ident] = item
                    case other:
                        assert_never(other)
            body = FieldsAnswer(fields)
        case other:
            assert_never(other)
    return hashlib.sha256(encode(replace(answer, body=body))).hexdigest()


def valid_actor(actor: ReviewActor, *, client: bool = False) -> bool:
    match actor.kind, actor.device:
        case "harness", "":
            return not client and actor.name == "skid standing grant"
        case "owner", "phone":
            return actor.name == ""
        case ("owner", "desktop") | ("author", "computer"):
            return _name(actor.name)
        case _:
            return False


def valid_receipt(value: Receipt) -> bool:
    if not _uuid(value.action) or not _uuid(value.handle) or not valid_actor(value.actor):
        return False
    if value.field and (value.reason != "invalid" or not valid_request_id(value.field)):
        return False
    match value.state:
        case "recorded" | "writing" | "responded" | "unknown" | "void":
            return value.reason == "" and value.winner is None
        case "closed":
            return value.reason in ("withdrawn", "ended") and value.winner is None
        case "refused":
            if value.reason == "settled":
                winner = value.winner
                if winner is None or winner.action == value.action or not _uuid(winner.action) or not valid_actor(winner.actor):
                    return False
                option = winner.option
                return option is None or (
                    valid_request_id(option.id) and option.kind in get_args(OptionKind.__value__)
                    and bool(option.label) and _line(option.label, CHOICE_LABEL_LIMIT)
                )
            return value.reason in ("withdrawn", "ended", "invalid") and value.winner is None
        case other:
            assert_never(other)


def _valid_message_question(value: MessageQuestion) -> bool:
    return (
        _uuid(value.id) and 0 < len(value.work_id.encode()) <= 256 and "\0" not in value.work_id
        and bool(value.message) and bool(value.fields)
        and all(item.ordinal == i and item.question and all(item.choices) for i, item in enumerate(value.fields))
        and (not value.answers or len(value.answers) == len(value.fields))
        and all(item.ordinal == i and all(map(attachment_name_and_digest, item.attachments))
                for i, item in enumerate(value.answers))
        and (value.status != "" or not value.answers and not value.answer_root)
        and (not value.reason or value.status == "refused")
    )


def _valid_document(value: Incoming) -> bool:
    match value:
        case RequestJournalEntry():
            return valid_receipt(value.receipt) and (
                value.answer == "" if value.receipt.state == "void" else _sha256(value.answer)
            )
        case RequestAnswerCall():
            return valid_answer(value.answer) and valid_actor(value.actor, client=True)
        case RequestObserveCall():
            return _uuid(value.handle) and _uuid(value.action) and valid_actor(value.actor, client=True)
        case MessageQuestion():
            return _valid_message_question(value)
        case other:
            assert_never(other)


def read_journal(data: bytes) -> dict[str, RequestJournalEntry]:
    entries: dict[str, RequestJournalEntry] = {}
    for line in data.split(b"\n")[:-1]:
        entry = decode(RequestJournalEntry, line)
        receipt = entry.receipt
        if prior := entries.get(receipt.action):
            previous = prior.receipt
            if (
                previous.handle != receipt.handle or previous.actor != receipt.actor
                or prior.answer != entry.answer or (previous.state, receipt.state) not in (
                    ("recorded", "writing"), ("recorded", "closed"),
                    ("writing", "responded"), ("writing", "unknown"),
                )
            ):
                raise ValueError("invalid requests journal transition")
        entries[receipt.action] = entry
    winners: dict[str, Receipt] = {}
    for entry in entries.values():
        receipt = entry.receipt
        if receipt.state not in ("refused", "void"):
            if receipt.handle in winners:
                raise ValueError("multiple winners for one request")
            winners[receipt.handle] = receipt
    for entry in entries.values():
        if winner := entry.receipt.winner:
            prior = winners.get(entry.receipt.handle)
            if prior is None or prior.action != winner.action or prior.actor != winner.actor:
                raise ValueError("unmatched requests journal winner")
    return entries


class RequestClosed(Exception):
    """The request no longer owns a native response."""


@dataclass(frozen=True, slots=True)
class QuestionFile:
    attachment: ReviewAttachment
    path: Path
    extracted: bool


@dataclass(frozen=True, slots=True)
class StagedRequestFiles:
    destination: Path
    fields: Mapping[str, tuple[QuestionFile, ...]]


@dataclass(frozen=True, slots=True)
class Answered:
    request: Request
    actor: ReviewActor
    answer: Answer
    files: Mapping[str, tuple[QuestionFile, ...]]


@dataclass(frozen=True, slots=True)
class _Open:
    request: Request
    size: int
    check: Callable[[Answer], str | None] | None


@dataclass(frozen=True, slots=True)
class _Won:
    winner: Winner
    digest: str
    phase: Literal["recorded", "writing", "responded"]

    def entry(self, handle: str) -> RequestJournalEntry:
        receipt = Receipt(self.winner.action, handle, self.phase, actor=self.winner.actor)
        return RequestJournalEntry(receipt, self.digest)


@dataclass(frozen=True, slots=True)
class _Withdrawn:
    pass


type State = Mapping[str, _Open | _Won | _Withdrawn]


@dataclass(frozen=True, slots=True)
class Raise:
    slot: _Open


@dataclass(frozen=True, slots=True)
class Submit:
    call: RequestAnswerCall
    prior: RequestJournalEntry | None
    verdict: _Fits | _Misfit


@dataclass(frozen=True, slots=True)
class Observe:
    call: RequestObserveCall
    prior: RequestJournalEntry | None


@dataclass(frozen=True, slots=True)
class Write:
    handle: str


@dataclass(frozen=True, slots=True)
class Ack:
    handle: str


@dataclass(frozen=True, slots=True)
class Withdraw:
    handle: str


@dataclass(frozen=True, slots=True)
class EndBinding:
    pass


type Event = Raise | Submit | Observe | Write | Ack | Withdraw | EndBinding


@dataclass(frozen=True, slots=True)
class Append:
    entry: RequestJournalEntry


@dataclass(frozen=True, slots=True)
class Reject:
    handle: str


@dataclass(frozen=True, slots=True)
class Changed:
    pass


type Effect = Append | Answered | Reject | RequestReply | Changed


@dataclass(frozen=True, slots=True)
class _Fits:
    option: WinnerOption | None = None
    files: Mapping[str, tuple[QuestionFile, ...]] = default_field(default_factory=dict)


@dataclass(frozen=True, slots=True)
class _Misfit:
    field: str = ""


def _matches_field(field: Field, value: FieldAnswer) -> bool:
    match field.body, value:
        case ChoiceField() as choice, ChoiceAnswer() as answer:
            offered = {item.id for item in choice.choices}
            return (
                all(ident in offered for ident in answer.chosen)
                and (not answer.other or choice.other)
                and (not answer.note or choice.note)
                and (not answer.attachments or choice.attachments)
                and (choice.multi or len(answer.chosen) + bool(answer.other) == 1)
            )
        case TextField(attachments=attachments), TextAnswer() as answer:
            return not answer.attachments or attachments
        case NumberField(integer), NumberAnswer(number):
            return not integer or number.removeprefix("-").isdigit()
        case BooleanField(), BooleanAnswer():
            return True
        case _:
            return False


def _fit(request: Request, answer: Answer) -> _Fits | _Misfit:
    if isinstance(answer.body, OptionAnswer):
        options = request.body.options if isinstance(request.body, Approval) else request.body.exits
        for option in options:
            if option.id == answer.body.id and (option.note or not answer.body.note):
                return _Fits(WinnerOption(option.id, option.kind, option.label))
        return _Misfit()
    if isinstance(request.body, Approval):
        return _Misfit()
    fields = answer.body.values
    for field in request.body.fields:
        part = fields.get(field.id)
        if (field.required if part is None else not _matches_field(field, part)):
            return _Misfit(field.id)
    extra = min(fields.keys() - {field.id for field in request.body.fields}, default=None)
    return _Fits() if extra is None else _Misfit(extra)


def _replay(prior: RequestJournalEntry, handle: str, digest: str = "") -> RequestReply:
    if prior.receipt.handle != handle or (digest and prior.answer and prior.answer != digest):
        return RequestReply(RequestCallError("reused"))
    return RequestReply(prior.receipt)


def _settle(entry: RequestJournalEntry, reason: Literal["ended", "withdrawn"]) -> RequestJournalEntry:
    match entry.receipt.state:
        case "recorded":
            return replace(entry, receipt=replace(entry.receipt, state="closed", reason=reason))
        case "writing":
            return replace(entry, receipt=replace(entry.receipt, state="unknown"))
        case "responded" | "closed" | "unknown" | "refused" | "void":
            return entry
        case other:
            assert_never(other)


def step(state: State, event: Event) -> tuple[State, tuple[Effect, ...]]:
    """Advance the binding. Submit and Observe carry a read from the journal index."""
    match event:
        case Raise(slot):
            return {**state, slot.request.handle: slot}, (Changed(),)
        case Observe(call, prior):
            if prior is not None:
                return state, (_replay(prior, call.handle),)
            receipt = Receipt(call.action, call.handle, "void", actor=call.actor)
            return state, (Append(RequestJournalEntry(receipt)), RequestReply(receipt))
        case Submit(call, prior, verdict):
            answer, actor = call.answer, call.actor
            handle, action, digest = answer.handle, answer.action, answer_digest(answer)
            if prior is not None:
                return state, (_replay(prior, handle, digest),)
            reason: Literal["ended", "withdrawn", "settled", "invalid"]
            winner = None
            field = ""
            match state.get(handle):
                case None:
                    reason = "ended"
                case _Withdrawn():
                    reason = "withdrawn"
                case _Won(winner=winner):
                    reason = "settled"
                case _Open(request=request):
                    match verdict:
                        case _Fits(option, files):
                            won = _Won(Winner(action, actor, option), digest, "recorded")
                            return {**state, handle: won}, (
                                Append(won.entry(handle)),
                                Answered(request, actor, answer, files),
                                Changed(),
                            )
                        case _Misfit(field):
                            reason = "invalid"
                        case other:
                            assert_never(other)
                case other:
                    assert_never(other)
            receipt = Receipt(action, handle, "refused", reason, field, winner, actor=actor)
            return state, (Append(RequestJournalEntry(receipt, digest)), RequestReply(receipt))
        case Write(handle) | Ack(handle):
            slot = state.get(handle)
            if not isinstance(slot, _Won):
                return state, ()
            phase: Literal["writing", "responded"]
            match event, slot.phase:
                case Write(), "recorded":
                    phase = "writing"
                case Ack(), "writing":
                    phase = "responded"
                case Ack(), "recorded":
                    raise AssertionError("native write acknowledged before writing was journaled")
                case _:
                    return state, ()
            updated = replace(slot, phase=phase)
            return {**state, handle: updated}, (Append(updated.entry(handle)),)
        case Withdraw(handle):
            match state.get(handle):
                case _Open():
                    return {**state, handle: _Withdrawn()}, (Reject(handle), Changed())
                case _Won(phase="recorded" | "writing") as won:
                    return {**state, handle: _Withdrawn()}, (Append(_settle(won.entry(handle), "withdrawn")),)
                case _Won() | _Withdrawn() | None:
                    pass
                case other:
                    assert_never(other)
            return state, ()
        case EndBinding():
            effects: list[Effect] = []
            changed = False
            for handle, slot in state.items():
                match slot:
                    case _Open():
                        effects.append(Reject(handle))
                        changed = True
                    case _Won(phase="recorded" | "writing") as won:
                        effects.append(Append(_settle(won.entry(handle), "ended")))
                    case _Won() | _Withdrawn():
                        pass
                    case other:
                        assert_never(other)
            if changed:
                effects.append(Changed())
            return {}, tuple(effects)
        case other:
            assert_never(other)


class Asked:
    def __init__(
        self, requests: Requests, handle: str, answer: asyncio.Future[Answered | None],
        file_owner: tuple[str, str] | None,
    ) -> None:
        self.handle = handle
        self._requests = requests
        self._answer = answer
        self._file_owner = file_owner

    def __enter__(self) -> Asked:
        return self

    def __exit__(self, *_: object) -> None:
        self.withdraw()

    def withdraw(self) -> None:
        self._requests.withdraw(self.handle)

    async def answer(self) -> Answered:
        answered = await asyncio.shield(self._answer)
        if answered is None:
            raise RequestClosed(self.handle)
        return answered

    def writing(self) -> None:
        if not self._requests._apply(Write(self.handle)):
            raise RequestClosed(self.handle)

    def wrote(self) -> None:
        if self._requests._apply(Ack(self.handle)):
            answered = cast(Answered, self._answer.result())
            if answered.files:
                assert self._file_owner is not None
                # The final receipt is ready before the history write runs.
                asyncio.get_running_loop().call_soon(self._requests._sent, self._file_owner, answered)


@dataclass(frozen=True, slots=True)
class _Journal:
    path: Path
    fd: int
    socket_name: str
    thread: str


class Requests:
    def __init__(
        self, *,
        journal: _Journal,
        actions: dict[str, RequestJournalEntry],
        changed: Callable[[], None],
        sent: Callable[[tuple[str, str], Answered], None],
        stop: asyncio.Event,
        request_files: Callable[[Path, str, str, str, str, FieldsAnswer], StagedRequestFiles | _Misfit | None],
    ) -> None:
        self._state: State = {}
        self._actions = actions
        self._answers: dict[str, asyncio.Future[Answered | None]] = {}
        self._final: dict[str, asyncio.Event] = {}
        self._failure: OSError | None = None
        self._journal = journal
        self._bound = False
        self._changed = changed
        self._sent = sent
        self.stopping = stop
        self._request_files = request_files

    @classmethod
    @asynccontextmanager
    async def open(
        cls, results: Path, thread: str, socket_name: str, *,
        changed: Callable[[], None],
        sent: Callable[[tuple[str, str], Answered], None],
        stop: asyncio.Event,
        replace_file: Callable[[Path, bytes], bool],
        request_files: Callable[[Path, str, str, str, str, FieldsAnswer], StagedRequestFiles | _Misfit | None],
    ) -> AsyncIterator[Requests]:
        path = results / f"requests-{hashlib.sha256(thread.encode()).hexdigest()}.ndjson"
        with ExitStack() as cleanup:
            try:
                lock = os.open(path.with_suffix(".lock"), os.O_CREAT | os.O_RDWR, 0o600)
                cleanup.callback(os.close, lock)
                while not stop.is_set():
                    try:
                        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                        break
                    except BlockingIOError:
                        await asyncio.sleep(0.05)
                else:
                    raise OSError("worker stopped while waiting for the journal lock")
                try:
                    data = path.read_bytes()
                except FileNotFoundError:
                    data = b""
                actions = {action: _settle(entry, "ended") for action, entry in read_journal(data).items()}
                replace_file(path, b"".join(encode(entry) + b"\n" for entry in actions.values()))
                fd = os.open(path, os.O_WRONLY | os.O_APPEND)
                cleanup.callback(os.close, fd)
            except (OSError, ValueError) as error:
                raise OSError(f"{path}: {error}") from error
            requests = cls(
                journal=_Journal(path, fd, socket_name, thread), actions=actions, changed=changed,
                sent=sent, stop=stop, request_files=request_files,
            )
            try:
                yield requests
            finally:
                if requests._failure is not None:
                    raise requests._failure

    def pending(self) -> tuple[Request, ...]:
        return tuple(slot.request for slot in self._state.values() if isinstance(slot, _Open))

    def listed(self) -> tuple[Request, ...]:
        listed: list[Request] = []
        size = 2  # array brackets
        for slot in self._state.values():
            if isinstance(slot, _Open):
                size += slot.size + bool(listed)  # comma before each request after the first
                if size > REQUESTS_LIMIT:
                    break
                listed.append(slot.request)
        return tuple(listed)

    def ask(
        self, requester: Requester, display: Display, body: Approval | Question, *,
        check: Callable[[Answer], str | None] | None = None, files: tuple[str, str] | None = None,
    ) -> Asked:
        if not self._bound or self._failure is not None:
            raise RequestClosed("provider binding closed")
        handle = str(uuid4())
        request = _normalize_request_strings(Request(handle, requester, display, body))
        if not valid_request(request):
            raise ValueError("invalid request")
        size = len(encode(request))
        if size > REQUEST_LIMIT:
            raise ValueError(f"invalid request: {size} bytes exceed the {REQUEST_LIMIT}-byte envelope")
        if isinstance(body, Question) and (files is None or not all(files)) and any(
            isinstance(field.body, ChoiceField | TextField) and field.body.attachments for field in body.fields
        ):
            raise ValueError("question files require a native thread and turn")
        answer: asyncio.Future[Answered | None] = asyncio.get_running_loop().create_future()
        self._answers[handle] = answer
        self._apply(Raise(_Open(request, size, check)))
        return Asked(self, handle, answer, files)

    def start_automatic(
        self, requester: Requester, display: Display, approval: Approval, option_id: str, *,
        scope_still_matches: Callable[[], bool],
    ) -> Asked | None:
        """Run under the adapter's synchronous native write hook."""
        if not scope_still_matches():
            return None
        if not any(o.id == option_id and o.kind == "allow_once" for o in approval.options):
            raise ValueError("automatic approval requires an offered one-time choice")
        asked = self.ask(requester, display, approval)
        slot = self._state[asked.handle]
        assert isinstance(slot, _Open)
        answer = Answer(asked.handle, str(uuid4()), OptionAnswer(option_id))
        verdict = _fit(slot.request, answer)
        assert isinstance(verdict, _Fits)
        actor = ReviewActor("harness", "skid standing grant")
        self._apply(Submit(RequestAnswerCall("request-answer", answer, actor), None, verdict))
        if self._failure is not None:
            raise self._failure
        asked.writing()
        return asked

    def withdraw(self, handle: str) -> None:
        self._apply(Withdraw(handle))

    def begin_binding(self) -> None:
        assert not self._bound
        self._bound = True

    def end_binding(self) -> None:
        if self._bound:
            self._bound = False
            self._apply(EndBinding())

    async def call(self, op: Literal["request-answer", "request-observe"], line: bytes) -> bytes:
        journal = self._journal
        line = line.removesuffix(b"\n")
        try:
            if len(line) > REQUEST_CALL_LIMIT:
                raise ValueError("request call exceeds wire limit")
            call = decode(RequestAnswerCall, line) if op == "request-answer" else decode(RequestObserveCall, line)
        except ValueError:
            return encode(RequestReply(RequestCallError("invalid")))

        staged: StagedRequestFiles | None = None
        effects: tuple[Effect, ...] = ()
        try:
            if isinstance(call, RequestObserveCall):
                effects = self._apply(Observe(call, self._actions.get(call.action)))
            else:
                answer = call.answer
                prior = self._actions.get(answer.action)
                verdict: _Fits | _Misfit = _Misfit()
                if prior is None and isinstance(slot := self._state.get(answer.handle), _Open):
                    verdict = _fit(slot.request, answer)
                    if isinstance(verdict, _Fits) and slot.check is not None:
                        try:
                            misfit = slot.check(answer)
                        except Exception as error:
                            logging.getLogger(__name__).warning(
                                "native request check failed for %s (%s)", answer.handle, type(error).__name__,
                            )
                            misfit = ""
                        if misfit is not None:
                            question = slot.request.body
                            verdict = _Misfit(misfit if isinstance(question, Question) and any(
                                item.id == misfit for item in question.fields
                            ) else "")
                    if isinstance(verdict, _Fits) and isinstance(answer.body, FieldsAnswer):
                        files = self._request_files(
                            journal.path.parent, journal.socket_name, journal.thread,
                            answer.handle, answer.action, answer.body,
                        )
                        match files:
                            case StagedRequestFiles() as staged:
                                verdict = replace(verdict, files=staged.fields)
                            case _Misfit() as verdict:
                                pass
                            case None:
                                pass
                            case other:
                                assert_never(other)
                effects = self._apply(Submit(call, prior, verdict))
        finally:
            if staged is not None and not any(isinstance(effect, Answered) for effect in effects):
                shutil.rmtree(staged.destination)
        if self._failure is not None:
            raise self._failure
        for effect in effects:
            match effect:
                case RequestReply():
                    return encode(effect)
                case Answered(answer=answer):
                    action = answer.action
                    await self._final[action].wait()
                    if self._failure is not None:
                        raise self._failure
                    return encode(RequestReply(self._actions[action].receipt))
                case Append() | Reject() | Changed():
                    pass
                case other:
                    assert_never(other)
        raise AssertionError("request transition did not reply")

    def _apply(self, event: Event) -> tuple[Effect, ...]:
        if self._failure is not None:
            return ()
        journal = self._journal
        state, effects = step(self._state, event)
        try:
            for effect in effects:
                if isinstance(effect, Append):
                    line = encode(effect.entry) + b"\n"
                    if os.write(journal.fd, line) != len(line):
                        raise OSError("short journal append")
                    os.fsync(journal.fd)
        except OSError as error:
            self._failure = OSError(f"{journal.path}: {error}")
            for ready in self._final.values():
                ready.set()
            self._final.clear()
            for answer in self._answers.values():
                answer.set_result(None)
            self._answers.clear()
            self.stopping.set()
            return ()
        self._state = state
        for effect in effects:
            match effect:
                case Append(entry):
                    action = entry.receipt.action
                    self._actions[action] = entry
                    if entry.receipt.state not in ("recorded", "writing") and (ready := self._final.pop(action, None)):
                        ready.set()
                case Answered():
                    self._final[effect.answer.action] = asyncio.Event()
                    self._answers.pop(effect.request.handle).set_result(effect)
                case Reject(handle):
                    self._answers.pop(handle).set_result(None)
                case Changed():
                    asyncio.get_running_loop().call_soon(self._changed)
                case RequestReply():
                    pass
                case other:
                    assert_never(other)
        return effects
