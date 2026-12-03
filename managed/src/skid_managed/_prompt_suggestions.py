"""An optional draft hint for an app-admitted input's completed native turn."""

from __future__ import annotations

import json
from pathlib import Path
from typing import TYPE_CHECKING

from ._prompt_text import BRIEF_BYTES, trim_prompt
from .codex_app_server import CodexAppServerResponseError
from .errors import AgentRuntimeDefect, AgentRuntimeError, UnsupportedCapability

if TYPE_CHECKING:
    from ._worker_codex import CodexWorker
    from .worker import Worker


# t3 v0.1.13, CodexAdapterV2.samplePromptSuggestion (MIT).
PREDICT = (
    "Predict the next message the user will send in this conversation. Reply with only that "
    "message, written as the user would type it, in under 20 words. Do not use tools. "
    "If there is no clear next step, reply with nothing."
)


def enabled(results: Path, thread: str) -> bool:
    if not thread or (results / f"delegation-{thread}.json").exists():
        return False
    try:
        settings = json.loads((results.parent / "workflows" / "settings.json").read_bytes())
        return settings["newThreads"]["environment"]["promptSuggestionsEnabled"] is True
    except (KeyError, OSError, TypeError, ValueError):
        return False


def hint_text(value: object) -> str:
    if isinstance(value, str):
        text = trim_prompt(value)
        try:
            if "\0" not in text and len(text.encode()) <= BRIEF_BYTES:
                return text
        except UnicodeEncodeError:
            pass
    return ""


async def sample_codex(worker: Worker, provider: CodexWorker, root: str) -> None:
    def current() -> None:
        if (
            worker.provider is not provider or not provider.connected or worker.retiring
            or worker.closed.is_set() or provider.busy()
            or worker.latest_native_run != (provider.thread_id, root, "completed")
            or not enabled(worker.results, worker.conversation.public)
        ):
            raise UnsupportedCapability("the conversation has changed")

    try:
        while provider._goal and provider._goal.get("status") == "active":
            provider.goal_changed.clear()
            await provider.goal_changed.wait()
        result = await provider.client.request(
            "thread/sample",
            {"threadId": provider.thread_id, "expectedTurnId": root, "prompt": PREDICT, "effort": "low"},
            timeout_seconds=35,
            on_write=current,
        )
        current()
    except (AgentRuntimeError, AgentRuntimeDefect, CodexAppServerResponseError, OSError, TimeoutError):
        return
    if not isinstance(result, dict) or result.get("sourceTurnId") != root:
        return
    text = hint_text(result.get("text"))
    if text and not text.startswith("Delegated task"):
        provider.prompt_suggestion = (root, text)
        provider.terminal.changed()
