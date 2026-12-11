"""A native MCP primitive form shared by ACP and Codex."""

from __future__ import annotations

import json
import math
from dataclasses import dataclass
from typing import TYPE_CHECKING, Any

from jsonschema import Draft202012Validator
from jsonschema.exceptions import SchemaError
from referencing import Registry

from ._requests import (
    LINE_LIMIT,
    BooleanAnswer,
    BooleanField,
    Choice,
    ChoiceAnswer,
    ChoiceField,
    Field,
    FieldsAnswer,
    NumberAnswer,
    NumberField,
    TextAnswer,
    TextField,
    single_line,
    valid_request_id,
)

if TYPE_CHECKING:
    from ._requests import Answer, FieldAnswer, Option


@dataclass(frozen=True, slots=True)
class _Member:
    name: str
    field: Field
    choices: dict[str, str]

    def value(self, answer: FieldAnswer) -> object:
        match answer:
            case ChoiceAnswer(chosen=chosen):
                values = [self.choices[ident] for ident in chosen]
                assert isinstance(self.field.body, ChoiceField)
                return values if self.field.body.multi else values[0]
            case TextAnswer(value) | BooleanAnswer(value):
                return value
            case NumberAnswer(value):
                number = json.loads(value)
                if type(number) is float and not math.isfinite(number):
                    raise ValueError("native number is out of range")
                return number


@dataclass(frozen=True, slots=True)
class Form:
    members: tuple[_Member, ...]
    exits: tuple[Option, ...]
    validator: Draft202012Validator

    @property
    def fields(self) -> tuple[Field, ...]:
        return tuple(member.field for member in self.members)

    def content(self, answer: FieldsAnswer) -> dict[str, object]:
        return {member.name: member.value(value) for member in self.members
                if (value := answer.values.get(member.field.id)) is not None}

    def check(self, answer: Answer) -> str | None:
        if not isinstance(answer.body, FieldsAnswer):
            return None
        try:
            content = self.content(answer.body)
        except ValueError:
            return ""
        for error in self.validator.iter_errors(content):
            name = next(iter(error.absolute_path), None)
            return next((member.field.id for member in self.members if member.name == name), "")
        return None


def _choices(spec: dict[str, Any]) -> tuple[dict[str, str], tuple[Choice, ...]]:
    forms = spec.get("oneOf", spec.get("anyOf"))
    if forms is not None:
        if not isinstance(forms, list) or any(not isinstance(form, dict) for form in forms):
            raise ValueError("invalid choice alternatives")
        rows = [(form.get("const"), form.get("title", form.get("const"))) for form in forms]
    else:
        enum = spec.get("enum")
        if not isinstance(enum, list):
            raise ValueError("array items must be choices")
        names = spec.get("enumNames") or []
        rows = [(value, names[i] if i < len(names) else value) for i, value in enumerate(enum)]
    values, choices = {}, []
    for index, (value, label) in enumerate(rows, 1):
        if not isinstance(value, str) or value in values.values() or not isinstance(label, str):
            raise ValueError("invalid native choice")
        display = single_line(label) or '""'
        if len(display.encode()) > LINE_LIMIT:
            raise ValueError("native choice label exceeds the display contract")
        ident = f"{index:04d}"
        values[ident] = value
        choices.append(Choice(ident, display))
    if not choices:
        raise ValueError("no native choices")
    return values, tuple(choices)


def parse_form(schema: object, exits: tuple[Option, ...]) -> Form:
    if not isinstance(schema, dict) or schema.get("type") not in (None, "object"):
        raise ValueError("invalid native form")
    properties = schema.get("properties", {})
    if not isinstance(properties, dict) or not all(isinstance(part, dict) for part in properties.values()):
        raise ValueError("expected a flat native form")
    required = schema.get("required", [])
    if not isinstance(required, list) or any(key not in properties for key in required):
        raise ValueError("invalid required field")
    # Forms are flat and self-contained. No runtime schema fetch is part of answering.
    def contains_ref(value: object) -> bool:
        if isinstance(value, dict):
            return bool(value.keys() & {"$ref", "$dynamicRef"}) or any(map(contains_ref, value.values()))
        return isinstance(value, list) and any(map(contains_ref, value))

    if contains_ref(schema):
        raise ValueError("form references a different schema")
    try:
        Draft202012Validator.check_schema(schema)
    except SchemaError as error:
        raise ValueError("invalid native form schema") from error
    validator = Draft202012Validator(schema, registry=Registry(), format_checker=Draft202012Validator.FORMAT_CHECKER)
    native_ids = {name for name in properties if valid_request_id(name)}
    members = []
    for index, (name, definition) in enumerate(properties.items(), 1):
        ident = name
        if not valid_request_id(ident):
            ident = f"field-{index}"
            while ident in native_ids:
                ident += "-"
        title = definition.get("title") or name or ident
        hints = [definition.get("description")]
        for key, phrase in (
            ("format", "format"), ("minimum", "at least"), ("maximum", "at most"),
            ("minLength", "minimum length"), ("maxLength", "maximum length"),
            ("minItems", "minimum choices"), ("maxItems", "maximum choices"), ("pattern", "pattern"),
        ):
            if key in definition:
                hints.append(f"{phrase} {definition[key]}")
        prompt = " · ".join(part for part in (title, *hints) if part)
        body: ChoiceField | TextField | NumberField | BooleanField
        default: FieldAnswer | None = None
        choices = {}
        candidate = definition.get("default")
        if candidate is not None and not validator.evolve(schema=definition).is_valid(candidate):
            candidate = None
        kind = definition.get("type")
        if kind == "array" or any(key in definition for key in ("oneOf", "anyOf", "enum")):
            spec = definition.get("items") if kind == "array" else definition
            if not isinstance(spec, dict):
                raise ValueError("array items must be choices")
            choices, offered = _choices(spec)
            multi = kind == "array"
            body = ChoiceField(offered, multi=multi, other=False, secret=False, note=False, attachments=False)
            if multi and isinstance(candidate, list) or not multi and isinstance(candidate, str):
                selected = candidate if multi else [candidate]
                if all(value in choices.values() for value in selected):
                    default = ChoiceAnswer(tuple(sorted(ident for ident, value in choices.items() if value in selected)))
        elif kind == "string":
            body = TextField(secret=False, attachments=False)
            if isinstance(candidate, str):
                default = TextAnswer(candidate)
        elif kind in ("number", "integer"):
            body = NumberField(integer=kind == "integer")
            if type(candidate) in (int, float) and (type(candidate) is int or math.isfinite(candidate)):
                default = NumberAnswer(str(int(candidate) if kind == "integer" else candidate))
        elif kind == "boolean":
            body = BooleanField()
            if type(candidate) is bool:
                default = BooleanAnswer(candidate)
        else:
            raise ValueError("unsupported native form field")
        members.append(_Member(name, Field(ident, prompt, name in required, body, default=default), choices))
    return Form(tuple(members), exits, validator)
