"""Decisions offered by the Codex keyboard client for its native callback types."""

from __future__ import annotations

import math
import shlex
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

from ._action_forms import field
from ._structured_output import OutputSchemaMismatch, parse_structured_output
from ._value_types import thaw_json_value
from .errors import ProtocolDefect


def policy_effect(decision: object) -> str:
    """Identify choices that change more than the immediate tool decision."""
    match decision:
        case "acceptForSession" | "approved_for_session" | "session":
            return "session"
        case "strict":
            return "strict-review"
        case {"_meta": {"persist": ("session" | "always") as scope}}:
            return scope
        case {"acceptWithExecpolicyAmendment": _}:
            return "command-rule"
        case {"applyNetworkPolicyAmendment": {"network_policy_amendment": {"action": str(action)}}}:
            return f"network-rule-{action}"
    return ""


def mcp_family(params: dict[str, Any]) -> str:
    mode = params.get("mode")
    if not isinstance(params.get("serverName"), str) or not params["serverName"]:
        return ""
    if mode == "url":
        return "mcp-unfillable"
    meta = params.get("_meta") or {}
    if not isinstance(meta, dict):
        return ""
    schema = params.get("requestedSchema")
    if mode != "form" or not isinstance(schema, dict) or schema.get("type") != "object":
        return ""
    fields = schema.get("properties")
    if not isinstance(fields, dict):
        return ""
    if not fields and schema.get("required"):
        return "mcp-unfillable"
    if kind := meta.get("codex_approval_kind"):
        return "mcp-permission" if kind == "mcp_tool_call" and not fields else ""
    if not fields:
        return "mcp-confirm"
    return "mcp-form"


@dataclass
class ElicitationForm:
    fields: list[dict[str, Any]]
    valid_content: Callable[[dict[str, Any]], bool]

    def response(self, answer: str) -> dict[str, Any] | None:
        if answer in ("decline", "cancel"):
            return {"action": answer, "content": None}
        try:
            content = thaw_json_value(parse_structured_output(answer))
        except OutputSchemaMismatch:
            return None
        if isinstance(content, dict) and self.valid_content(content):
            return {"action": "accept", "content": content}
        return None


def _elicitation_field(key: str, definition: object, required: bool) -> dict[str, Any] | None:
    if not isinstance(definition, dict) or not key:
        return None
    match definition.get("type"):
        case "string":
            kind = "text"
        case "integer" | "boolean" as kind:
            pass
        case _:
            return None
    title = definition.get("title")
    row = field(key, title if isinstance(title, str) and title else key, kind, required=required)
    if "oneOf" in definition:
        options = definition["oneOf"]
        if not isinstance(options, list) or not all(
            isinstance(option, dict) and isinstance(option.get("const"), str) for option in options
        ):
            return None
        values = [option["const"] for option in options]
        names = [option.get("title") for option in options]
    else:
        values = definition.get("enum")
        names = definition.get("enumNames")
    if values is not None:
        if (
            kind != "text"
            or not isinstance(values, list)
            or not values
            or not all(isinstance(value, str) for value in values)
        ):
            return None
        row.update(kind="choice", choices=values)
        if isinstance(names, list):
            labels = {
                value: label
                for value, label in zip(values, names, strict=False)
                if isinstance(label, str) and label and label != value
            }
            if labels:
                row["choiceLabels"] = labels
    hints = []
    if kind == "text":
        formats = {"email": "email address", "uri": "absolute URI", "date": "date (YYYY-MM-DD)",
                   "date-time": "date and time with a time zone"}
        if isinstance(name := definition.get("format"), str) and name in formats:
            hints.append(formats[name])
        for keyword, qualifier in (("minLength", "at least"), ("maxLength", "at most")):
            if type(length := definition.get(keyword)) is int:
                hints.append(f"{qualifier} {length} characters")
    elif kind == "integer":
        for keyword, qualifier in (("minimum", "at least"), ("maximum", "at most")):
            if (bound := definition.get(keyword)) is None:
                continue
            if type(bound) not in (int, float) or type(bound) is float and not math.isfinite(bound):
                return None
            limit = math.ceil(bound) if keyword == "minimum" else math.floor(bound)
            if keyword == "minimum" and limit >= 2**63 or keyword == "maximum" and limit < -(2**63):
                return None  # No value this integer editor can send satisfies the bound.
            if -(2**63) <= limit < 2**63:
                if keyword == "minimum":
                    row["min"] = limit
                hints.append(f"{qualifier} {limit}")
    if isinstance(description := definition.get("description"), str) and description:
        hints.append(description)
    if hints:
        row["description"] = " · ".join(hints)
    return row


def elicitation_form(schema: dict[str, Any]) -> ElicitationForm | None:
    """Describe the native fields, or return None when required information cannot be entered."""
    from jsonschema import Draft202012Validator

    properties = schema["properties"]
    required = schema.get("required", [])
    if not isinstance(required, list) or any(
        not isinstance(key, str) or key not in properties for key in required
    ):
        return None
    result = []
    for key, definition in properties.items():
        row = _elicitation_field(key, definition, key in required)
        if row is None:
            if key in required:
                return None
            continue
        default = definition.get("default")
        if row["kind"] == "integer" and default is not None:
            if type(default) is float and default.is_integer():
                default = int(default)
            if type(default) is not int or not -(2**63) <= default < 2**63:
                default = None
        if default is not None and Draft202012Validator(
            definition, format_checker=Draft202012Validator.FORMAT_CHECKER
        ).is_valid(default):
            row["default"] = default
        result.append(row)
    # Only displayed keys may travel back, even if a server offered other optional fields.
    validator = Draft202012Validator(
        {
            **schema,
            "properties": {row["key"]: properties[row["key"]] for row in result},
            "additionalProperties": False,
        },
        format_checker=Draft202012Validator.FORMAT_CHECKER,
    )
    return ElicitationForm(result, validator.is_valid)


def mcp_choices(family: str, params: dict[str, Any]) -> dict[str, dict[str, Any]]:
    allow: dict[str, Any] = {"action": "accept", "content": None}
    decline = {"action": "decline", "content": None}
    cancel: dict[str, Any] = {"action": "cancel", "content": None}
    choices = {"allow once": allow}
    if family in ("mcp-confirm", "mcp-permission"):
        persistence = (params.get("_meta") or {}).get("persist", [])
        if isinstance(persistence, str):
            persistence = [persistence]
        subject = "this tool" if family == "mcp-permission" else "this request"
        for value, label in (
            ("session", f"allow {subject} for this session"),
            ("always", f"always allow {subject}"),
        ):
            if isinstance(persistence, list) and value in persistence:
                choices[label] = {**allow, "_meta": {"persist": value}}
    if family == "mcp-permission":
        cancel["_meta"] = {"codex_approval_cancellation_reason": "user"}
    else:
        choices["decline"] = decline
    choices["cancel"] = cancel
    return choices


def command_choices(params: dict[str, Any]) -> dict[str, Any]:
    offered = params.get("availableDecisions")
    if offered is None:
        # Match the TUI's default_exec_approval_decisions when the optional list is absent.
        defaults: list[Any] = ["accept"]
        if params.get("networkApprovalContext") is not None:
            defaults.append("acceptForSession")
            for rule in params.get("proposedNetworkPolicyAmendments") or []:
                if rule.get("action") == "allow":
                    defaults.append(
                        {"applyNetworkPolicyAmendment": {"network_policy_amendment": rule}}
                    )
                    break
        elif params.get("additionalPermissions") is None and (
            prefix := params.get("proposedExecpolicyAmendment")
        ):
            defaults.append({"acceptWithExecpolicyAmendment": {"execpolicy_amendment": prefix}})
        defaults.append("cancel")
        offered = defaults
    if not isinstance(offered, list):
        raise ProtocolDefect("Codex returned invalid approval choices")
    choices: dict[str, Any] = {}
    labels = {
        "accept": "allow once",
        "acceptForSession": "allow this session",
        "decline": "deny and continue",
        "cancel": "cancel turn",
    }
    for decision in offered:
        match decision:
            case str() if decision in labels:
                label = labels[decision]
            case {"acceptWithExecpolicyAmendment": {"execpolicy_amendment": list(prefix)}}:
                if not prefix or not all(isinstance(part, str) for part in prefix):
                    continue
                command = shlex.join(prefix)
                if "\n" in command or "\r" in command:
                    continue
                label = f"allow future commands starting with {command}"
            case {
                "applyNetworkPolicyAmendment": {
                    "network_policy_amendment": {
                        "host": str(host),
                        "action": ("allow" | "deny") as action,
                    }
                }
            }:
                label = f"{action} future network access to {host}"
            case _:
                continue
        choices[label] = decision
    return choices
