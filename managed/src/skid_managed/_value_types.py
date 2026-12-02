"""Validate and freeze JSON values used by native provider forms."""

from __future__ import annotations

import math
from collections.abc import Iterator, Mapping


class JsonValueError(ValueError):
    """A caller supplied a value outside the bounded canonical JSON domain."""


_MAX_JSON_DEPTH = 64

_MIN_JSON_INTEGER = -(2**63)

_MAX_JSON_INTEGER = 2**63 - 1


class FrozenJsonDict(Mapping[str, object]):
    """An immutable mapping containing recursively frozen JSON values."""

    __slots__ = ("__items",)

    def __init__(self, value: Mapping[str, object] | None = None) -> None:
        source = {} if value is None else value
        if not isinstance(source, Mapping):
            raise JsonValueError("frozen JSON objects require a mapping")
        self.__items = _freeze_mapping_items(source, context="value", active=set(), depth=0)

    @classmethod
    def _of_frozen_items(cls, items: tuple[tuple[str, JsonValue], ...]) -> FrozenJsonDict:
        instance = object.__new__(cls)
        instance.__items = items
        return instance

    def __setattr__(self, name: str, value: object) -> None:
        if name == "_FrozenJsonDict__items" and not hasattr(self, name):
            super().__setattr__(name, value)
            return
        raise AttributeError("FrozenJsonDict is immutable")

    def __getitem__(self, key: str) -> object:
        if not isinstance(key, str):
            raise TypeError("frozen JSON object keys must be strings")
        for candidate, value in self.__items:
            if candidate == key:
                return value
        raise KeyError(key)

    def __iter__(self) -> Iterator[str]:
        return (key for key, _value in self.__items)

    def __len__(self) -> int:
        return len(self.__items)

    def __repr__(self) -> str:
        return f"FrozenJsonDict({dict(self.items())!r})"

    def __hash__(self) -> int:
        return hash(frozenset(self.__items))


type JsonScalar = None | bool | int | float | str

type JsonValue = JsonScalar | tuple[JsonValue, ...] | FrozenJsonDict


def freeze_json_value(value: object, *, context: str = "value") -> JsonValue:
    """Validate and recursively freeze one JSON value in linear time."""
    return _freeze_json_value(value, context=context, active=set(), depth=0)


def thaw_json_value(value: object) -> object:
    """Return ordinary dict/list JSON data for serializers and wire encoders."""
    if isinstance(value, FrozenJsonDict):
        return {key: thaw_json_value(child) for key, child in value.items()}
    if isinstance(value, tuple):
        return [thaw_json_value(child) for child in value]
    return value


def _freeze_json_value(
    value: object,
    *,
    context: str,
    active: set[int],
    depth: int,
) -> JsonValue:
    if depth > _MAX_JSON_DEPTH:
        raise JsonValueError(f"{context} exceeds the maximum JSON nesting depth")
    if value is None:
        return None
    if type(value) is bool:
        return bool(value)
    if type(value) is int:
        if not _MIN_JSON_INTEGER <= value <= _MAX_JSON_INTEGER:
            raise JsonValueError(f"{context} integers must fit in signed 64 bits")
        return int(value)
    if type(value) is str:
        return str(value)
    if type(value) is float:
        if not math.isfinite(value):
            raise JsonValueError(f"{context} numbers must be finite")
        return value
    if isinstance(value, Mapping):
        return FrozenJsonDict._of_frozen_items(
            _freeze_mapping_items(value, context=context, active=active, depth=depth)
        )
    if isinstance(value, tuple | list):
        identity = id(value)
        if identity in active:
            raise JsonValueError(f"{context} must not contain a reference cycle")
        active.add(identity)
        try:
            return tuple(
                _freeze_json_value(
                    child,
                    context=f"{context}[{index}]",
                    active=active,
                    depth=depth + 1,
                )
                for index, child in enumerate(value)
            )
        finally:
            active.remove(identity)
    raise JsonValueError(f"{context} must contain JSON-safe values; got {type(value).__name__}")


def _freeze_mapping_items(
    source: Mapping[str, object],
    *,
    context: str,
    active: set[int],
    depth: int,
) -> tuple[tuple[str, JsonValue], ...]:
    identity = id(source)
    if identity in active:
        raise JsonValueError(f"{context} must not contain a reference cycle")
    active.add(identity)
    try:
        items: list[tuple[str, JsonValue]] = []
        for key, child in source.items():
            if type(key) is not str:
                raise JsonValueError(f"{context} object keys must be strings")
            items.append(
                (
                    key,
                    _freeze_json_value(
                        child,
                        context=f"{context}.{key}",
                        active=active,
                        depth=depth + 1,
                    ),
                )
            )
    finally:
        active.remove(identity)
    return tuple(items)
