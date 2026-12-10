"""Translate native callback values once and keep their exact reply behind each option."""

from __future__ import annotations

import json
import shlex
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING, Any, cast

from ._input_attachments import file_lines
from ._request_forms import parse_form
from ._requests import (
    LINE_LIMIT,
    Answer,
    Answered,
    Approval,
    Choice,
    ChoiceAnswer,
    ChoiceField,
    CommandOperation,
    Display,
    Field,
    FileChange,
    FilesOperation,
    MCPToolOperation,
    NetworkOperation,
    Option,
    OptionAnswer,
    OptionKind,
    PermissionPath,
    Permissions,
    PermissionsOperation,
    Question,
    RawJSON,
    StdinOperation,
    TextAnswer,
    TextField,
    UnknownOperation,
    URLOperation,
    single_line,
    valid_request_id,
)
from ._review_items import visible_text

if TYPE_CHECKING:
    from ._requests import Operation
    from .codex_app_server import CodexServerRequest


@dataclass(frozen=True, slots=True)
class Offer:
    display: Display
    body: Approval | Question
    respond: Callable[[Answered], dict[str, object]]
    check: Callable[[Answer], str | None] | None = None


def _clip(value: str, limit: int) -> tuple[str, int]:
    raw = value.encode("utf-8", errors="replace")
    if len(raw) <= limit:
        return value, 0
    prefix = raw[: limit - 36].decode("utf-8", errors="ignore")
    return prefix, len(raw) - len(prefix.encode())


def _shown(text: str, limit: int = LINE_LIMIT, *, multiline: bool = False) -> str:
    value, omitted = _clip(visible_text(text) if multiline else single_line(text), limit)
    return f"{value}… {omitted} bytes omitted" if omitted else value


def _json(value: object) -> str:
    return json.dumps(
        value, ensure_ascii=False, sort_keys=True, separators=(",", ":"), allow_nan=False
    )


def _display(summary: str, context: str, detail: str, previews: tuple[str, ...] = ()) -> Display:
    return Display(
        _shown(summary) or "codex request",
        _shown(context),
        tuple(_shown(row) for row in previews if row)[:3],
        details=_shown(detail, 13_000, multiline=True),
    )


def _permission_part(value: object) -> Permissions | None:
    if not isinstance(value, dict):
        return None
    native = cast(dict[str, Any], value)
    filesystem, network = native.get("fileSystem") or {}, native.get("network") or {}
    paths = []
    for entry in filesystem.get("entries") or ():
        match entry:
            case {
                "path": {"type": ("path" | "glob" | "special") as kind, "value": path},
                "access": ("read" | "write" | "deny") as access,
            }:
                text = path if isinstance(path, str) else _json(path)
                paths.append(PermissionPath(kind, text, access))
    if not paths:
        for access in ("read", "write"):
            paths.extend(
                PermissionPath("path", p, access)
                for p in filesystem.get(access) or ()
                if isinstance(p, str) and p
            )
    network_enabled = network.get("enabled") is True
    return Permissions(tuple(paths), network=network_enabled) if paths or network_enabled else None


def _files(raw: object) -> tuple[FileChange, ...]:
    if not isinstance(raw, list):
        return ()
    result = []
    for change in raw:
        match change:
            case {
                "path": str(path),
                "kind": {"type": ("add" | "delete" | "update") as kind, **parts},
                "diff": str(diff),
            } if path:
                content, omitted = _clip(diff, max(1300, 28_000 // len(raw)))
                counts = (
                    sum(
                        line.startswith("+") and not line.startswith("+++")
                        for line in diff.splitlines()
                    ),
                    sum(
                        line.startswith("-") and not line.startswith("---")
                        for line in diff.splitlines()
                    ),
                )
                action = {"add": "create", "update": "edit", "delete": "delete"}[kind]
                result.append(
                    FileChange(
                        path,
                        str(parts.get("move_path") or ""),
                        change=action,
                        added=counts[0],
                        removed=counts[1],
                        diff=content,
                        omitted=omitted,
                    )
                )
    return tuple(result)


def _option_choice(decision: object, session_effect: str) -> tuple[OptionKind, str]:
    match decision:
        case "accept" | "approved":
            return "allow_once", "allow once"
        case "acceptForSession" | "approved_for_session":
            return "allow_always", f"{session_effect} · this session"
        case "decline" | "denied":
            return "reject_once", "deny"
        case "cancel" | "abort":
            return "stop", "deny and stop the turn"
        case {"acceptWithExecpolicyAmendment": {"execpolicy_amendment": list(prefix)}} if all(
            isinstance(part, str) for part in prefix
        ):
            return (
                "allow_always",
                f"allow commands starting with {shlex.join(prefix)} · saved to codex rules",
            )
        case {
            "applyNetworkPolicyAmendment": {
                "network_policy_amendment": {
                    "host": str(host),
                    "action": ("allow" | "deny") as action,
                }
            }
        }:
            return (
                "allow_always" if action == "allow" else "reject_always"
            ), f"{action} {host} · saved to codex rules"
        case _:
            return "other", f"{_json(decision)} (codex's words)"


def _approval(
    operation: Operation, display: Display, choices: list[tuple[OptionKind, str, dict[str, object]]]
) -> Offer:
    # The first highlighted choice can only affect this request. Otherwise
    # preserve Codex's order, using position, never a human label, as identity.
    for i, (kind, _, _) in enumerate(choices):
        if kind in ("allow_once", "reject_once", "stop"):
            choices.insert(0, choices.pop(i))
            break
    options = tuple(
        Option(f"o{i}", kind, single_line(label), False) for i, (kind, label, _) in enumerate(choices, 1)
    )
    native = {option.id: choice[2] for option, choice in zip(options, choices, strict=True)}

    def reply(answered: Answered) -> dict[str, object]:
        answer = answered.answer.body
        assert isinstance(answer, OptionAnswer)
        return native[answer.id]

    return Offer(display, Approval(operation, options), reply)


def _command(params: dict[str, Any], context: str, detail: str) -> Offer:
    command = params.get("command") or ""
    cwd, reason = params.get("cwd") or "", params.get("reason") or ""
    permissions = _permission_part(params.get("additionalPermissions"))
    session_effect = "allow this command"
    offered = params.get("availableDecisions")
    if network := params.get("networkApprovalContext"):
        host, protocol = network["host"], network["protocol"]
        operation: Operation = NetworkOperation(host, protocol, command)
        summary = f"connect to {host}"
        session_effect = f"allow {host}"
        defaults: list[object] = ["accept", "acceptForSession"]
        for rule in params.get("proposedNetworkPolicyAmendments") or ():
            if rule.get("action") == "allow":
                defaults.append({"applyNetworkPolicyAmendment": {"network_policy_amendment": rule}})
                break
        defaults.append("cancel")
    elif params.get("kind") == "writeStdin":
        operation = StdinOperation(str(params.get("itemId") or "terminal"), command, permissions)
        summary, defaults = "type into the running terminal", ["accept", "cancel"]
    else:
        summary = f"run {command}"
        if not command or len(summary.encode()) > LINE_LIMIT or "\n" in command or "\r" in command:
            summary = "run the requested command"
        operation = (
            CommandOperation(command, cwd, reason, permissions)
            if command
            else UnknownOperation("command", _shown(detail, 8000, multiline=True))
        )
        defaults = ["accept"]
        if params.get("kind") == "humanCommand":
            defaults.append("decline")
        elif permissions is None and (prefix := params.get("proposedExecpolicyAmendment")):
            defaults.append({"acceptWithExecpolicyAmendment": {"execpolicy_amendment": prefix}})
        defaults.append("cancel")
    display = _display(summary, context, detail)
    return _approval(
        operation,
        display,
        [
            (*_option_choice(decision, session_effect), {"decision": decision})
            for decision in (offered if isinstance(offered, list) and offered else defaults)
        ],
    )


def _user_input(params: dict[str, Any], context: str, has_turn: bool) -> Offer:
    fields, native = [], {}
    questions = params.get("questions") or ()
    known_ids = {str(question["id"]) for question in questions}
    for index, question in enumerate(questions, 1):
        original = str(question["id"])
        ident = original
        if not valid_request_id(ident) or ident in native:
            ident = f"field-{index}"
            while ident in known_ids or ident in native:
                ident += "-"
        options = question.get("options") or ()
        by_id = {f"c{i}": v["label"] for i, v in enumerate(options, 1)}
        other = bool(by_id) and question.get("isOther") is True
        secret = question.get("isSecret") is True
        prompt = _shown(question["question"], 5000, multiline=True)
        if by_id:
            choices = tuple(
                Choice(
                    k,
                    single_line(v["label"]) or '""',
                    _shown(v.get("description") or "", 5000, multiline=True),
                )
                for k, v in zip(by_id, options, strict=True)
            )
            body = ChoiceField(choices, False, other, secret and other, True, other and has_turn)
        else:
            body = TextField(secret, has_turn)
        fields.append(Field(ident, prompt or "provide an answer", True, body))
        native[ident] = original, by_id
    if not fields:
        return _approval(
            UnknownOperation("item/tool/requestUserInput", ""),
            _display("answer an empty question", context, ""),
            [
                ("reject_once", "skip", {"answers": {}}),
            ],
        )
    skip = Option("skip", "reject_once", "skip", False)

    def reply(answered: Answered) -> dict[str, object]:
        answer = answered.answer.body
        if isinstance(answer, OptionAnswer):
            return {"answers": {}}
        answers = {}
        for field, (original, labels) in native.items():
            part = answer.values[field]
            files = file_lines(answered.files.get(field, ()))
            if isinstance(part, ChoiceAnswer):
                items = [labels[ident] for ident in part.chosen]
                if part.other:
                    items.append("None of the above")
                note = "\n".join(text for text in (part.other, part.note, files) if text)
            else:
                assert isinstance(part, TextAnswer)
                items = []
                note = "\n".join(text for text in (part.value, files) if text)
            if note:
                items.append(f"user_note: {note}")
            answers[original] = {"answers": items}
        return {"answers": answers}

    summary = "answer " + (fields[0].prompt if len(fields) == 1 else f"{len(fields)} questions")
    return Offer(_display(summary, context, ""), Question(tuple(fields), (skip,)), reply)


def _elicitation(params: dict[str, Any], context: str, detail: str, *, root_tool: bool) -> Offer:
    server = str(params.get("serverName") or "mcp")
    raw_meta = params.get("_meta")
    meta = raw_meta if isinstance(raw_meta, dict) else {}
    message = str(params.get("message") or params.get("title") or "requested information")
    decline = {"action": "decline", "content": None}
    cancel: dict[str, object] = {"action": "cancel", "content": None}
    accept = {"action": "accept", "content": None}
    mode = params.get("mode")
    if mode == "url":
        url = params.get("url") or ""
        return _approval(
            URLOperation(server, url),
            _display(f"open {url}", context, detail),
            [
                ("allow_once", "continue after opening the url", accept),
                ("reject_once", "decline", decline),
                ("stop", "cancel", cancel),
            ],
        )
    schema = params.get("requestedSchema")
    if (
        mode in ("form", "openai/form", "openaiForm")
        and isinstance(schema, dict)
        and schema.get("properties")
    ):
        exits = (
            Option("decline", "reject_once", "decline", False),
            Option("cancel", "stop", "cancel", False),
        )
        try:
            form = parse_form(schema, exits)
        except ValueError:
            return _approval(
                UnknownOperation("mcp form", _shown(detail, 8000, multiline=True)),
                _display(f"respond to {server} · unsupported form", context, detail),
                [("reject_once", "decline", decline), ("stop", "cancel", cancel)],
            )

        def reply(answered: Answered) -> dict[str, object]:
            answer = answered.answer.body
            if isinstance(answer, OptionAnswer):
                return decline if answer.id == "decline" else cancel
            return {"action": "accept", "content": form.content(answer)}

        return Offer(
            _display(f"answer {server} · {message}", context, detail),
            Question(form.fields, exits),
            reply,
            form.check,
        )

    kind, tool = meta.get("codex_approval_kind"), str(meta.get("tool_name") or "")
    if kind == "tool_suggestion":
        # Codex's app-link UI does the external setup separately before it
        # resolves the callback. Do not impersonate an install or a login.
        return _approval(
            UnknownOperation("tool_suggestion", _shown(detail, 8000, multiline=True)),
            _display(f"configure {server} · {message}", context, detail),
            [
                ("other", "accept · after setup", accept),
                ("other", "decline", decline),
                ("other", "cancel", cancel),
            ],
        )
    subject = f"{server} · {tool}" if tool else server
    operation = (
        MCPToolOperation(
            server,
            tool,
            RawJSON(_json(meta["tool_params"]))
            if isinstance(meta.get("tool_params"), dict)
            and len(_json(meta["tool_params"]).encode()) <= 26_000
            else None,
        )
        if tool
        else UnknownOperation("mcp confirmation", _shown(detail, 8000, multiline=True))
    )
    is_tool = kind == "mcp_tool_call"
    choices: list[tuple[OptionKind, str, dict[str, object]]] = [
        ("allow_once", "allow once", accept)
    ]
    if not root_tool:
        persistence = meta.get("persist") or ()
        for scope, label in (
            ("session", f"allow {subject} · this session"),
            ("always", f"allow {subject} · always"),
        ):
            if scope in persistence:
                choices.append(("allow_always", label, {**accept, "_meta": {"persist": scope}}))
    if is_tool:
        cancel["_meta"] = {"codex_approval_cancellation_reason": "user"}
    else:
        choices.append(("reject_once", "decline", decline))
    choices.append(("stop", "cancel", cancel))
    return _approval(operation, _display(f"call {subject} · {message}", context, detail), choices)


def offer(
    request: CodexServerRequest, context: str, detail: str, changes: object, *, root_tool: bool
) -> Offer:
    params = request.params
    method = request.method
    if method == "item/commandExecution/requestApproval":
        return _command(params, context, detail)
    if method == "item/tool/requestUserInput":
        return _user_input(params, context, isinstance(params.get("turnId"), str))
    if method == "mcpServer/elicitation/request":
        return _elicitation(params, context, detail, root_tool=root_tool)
    if method == "item/permissions/requestApproval":
        native = params.get("permissions") or {}
        permissions = _permission_part(native)
        operation = (
            PermissionsOperation(
                permissions.paths,
                network=permissions.network,
                cwd=str(params.get("cwd") or ""),
                reason=str(params.get("reason") or ""),
            )
            if permissions
            else UnknownOperation(method, _shown(detail, 8000, multiline=True))
        )
        return _approval(
            operation,
            _display("grant sandbox permissions", context, detail),
            [
                (
                    "allow_always",
                    "allow these permissions · this turn",
                    {"permissions": native, "scope": "turn"},
                ),
                (
                    "allow_always",
                    "allow these permissions · this turn, strict automatic review",
                    {"permissions": native, "scope": "turn", "strictAutoReview": True},
                ),
                (
                    "allow_always",
                    "allow these permissions · this session",
                    {"permissions": native, "scope": "session"},
                ),
                ("reject_once", "deny", {"permissions": {}, "scope": "turn"}),
            ],
        )
    if method == "item/fileChange/requestApproval":
        files = _files(changes)
        grant = str(params.get("grantRoot") or "")
        operation = (
            FilesOperation(files, str(params.get("reason") or ""), grant)
            if files
            else UnknownOperation(method, _shown(detail, 8000, multiline=True))
        )
        summary = (
            f"edit {Path(files[0].path).name}" if files else "edit files · changes not available"
        )
        return _approval(
            operation,
            _display(summary, context, detail),
            [
                (
                    *_option_choice(
                        choice, f"allow edits under {grant}" if grant else "allow these file edits"
                    ),
                    {"decision": choice},
                )
                for choice in ("accept", "acceptForSession", "decline", "cancel")
            ],
        )
    return _approval(
        UnknownOperation(method, _shown(detail, 8000, multiline=True)),
        _display("decide on the native request", context, detail),
        [
            (*_option_choice(choice, "allow this operation"), {"decision": choice})
            for choice in ("approved", "approved_for_session", "denied", "abort")
        ],
    )
