"""Optional native operations, checked at their dispatch boundaries."""

from __future__ import annotations

from collections.abc import Callable
from pathlib import Path
from typing import TYPE_CHECKING, Any, Protocol, runtime_checkable

from .errors import UnsupportedCapability

if TYPE_CHECKING:
    from ._input_attachments import ComposedInput, Input
    from ._input_history import InputBindings, TimedInput
    from .worker import Outcome


def require[T](provider: object, operation: type[T]) -> T:
    if isinstance(provider, operation):
        return provider
    raise UnsupportedCapability("The selected provider does not implement this operation")


@runtime_checkable
class NativeQueue(Protocol):
    async def enqueue(
        self, text: Input, action: str, admitted: Callable[[str, str], None]
    ) -> Outcome: ...
    async def queued_item(
        self, action: str, payload_sha256: str, expected: ComposedInput | None = None, /
    ) -> str | None: ...
    async def recall_queued(
        self, action: str, payload_sha256: str, expected: ComposedInput | None = None, /
    ) -> str | None: ...


@runtime_checkable
class Steering(Protocol):
    async def steer(self, text: Input, action: str) -> tuple[str, str] | None: ...


@runtime_checkable
class ExactSteering(Protocol):
    async def steer_exact(self, text: Input, action: str, expected: str) -> tuple[str, str] | None: ...


@runtime_checkable
class Interruption(Protocol):
    async def interrupt(self, expected: str | None = None) -> None: ...


@runtime_checkable
class GoalControls(Protocol):
    async def inspect_goal(self, target: str) -> tuple[str, str]: ...
    async def stop_goal_turn(self, root: str, goal: list[Any]) -> str: ...
    async def clear_selected_goal(self, action: str, goal: list[Any]) -> str: ...
    async def goal_clear_receipt(self, action: str, goal: list[Any]) -> str | None: ...


@runtime_checkable
class PromptRewind(Protocol):
    async def rewind_prompt(self, turn: str, item: str, /) -> tuple[str, set[str]]: ...


@runtime_checkable
class InputHistory(Protocol):
    async def prior_inputs(
        self, home: Path, account: str, threads: dict[str, InputBindings], project: str | None, /
    ) -> tuple[list[TimedInput], bool]: ...


@runtime_checkable
class ShellSource(Protocol):
    async def shell_source(self, native: str, turn: str, item: str) -> dict[str, Any] | None: ...


@runtime_checkable
class ModelSelection(Protocol):
    async def models(self) -> list[str]: ...
    async def select_queued_model(self, model: str, *, on_native_reply: Callable[[str], None]) -> None: ...


@runtime_checkable
class Compaction(Protocol):
    async def compact(
        self, action: str, instructions: str, completed: Callable[[str, str], None]
    ) -> None: ...
    async def compact_boundary(self, action: str) -> str | None: ...


@runtime_checkable
class ProjectInitialization(Protocol):
    async def initialize_project(
        self,
        args: dict[str, Any],
        action: str,
        /,
        on_native_reply: Callable[[str], None],
        *,
        preset_target: str = "",
    ) -> tuple[str, str, str]: ...


@runtime_checkable
class ProviderActions(Protocol):
    async def act(
        self,
        operation: str,
        target_id: str,
        args: dict[str, Any],
        /,
        on_native_reply: Callable[[str], None],
    ) -> str: ...
