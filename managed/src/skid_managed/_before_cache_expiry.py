"""Run opted-in Claude compaction two minutes before a known prompt cache expiry."""

from __future__ import annotations

import asyncio
import logging
import sqlite3
from time import time
from typing import TYPE_CHECKING
from uuid import UUID, uuid5

from ._idle_compaction import MIN_TOKENS, ClaudeContextSample
from .errors import AgentRuntimeDefect, AgentRuntimeError

if TYPE_CHECKING:
    from .worker import Worker


async def compact_before_expiry(worker: Worker) -> None:
    # Only live completion events arm a timer. Restarting skips an old deadline.
    seen: tuple[str, str, str] | None = None
    armed: ClaudeContextSample | None = None
    delay: float | None = None
    changed = worker.compaction_changed
    while True:
        try:
            async with asyncio.timeout(delay):
                await changed.wait()
        except TimeoutError:
            pass
        changed.clear()
        delay = None
        edge = worker.last_compaction_run
        if not edge or edge[2] != "completed":
            armed = None
            continue
        try:
            enabled = worker.compaction_mode().effective == "beforeCacheExpires"
            if not enabled:
                seen, armed = edge, None
                continue
            if edge != seen:
                sample = await worker.claude_context_sample()
                armed = None
                if (
                    sample is None
                    or not sample.completed
                    or (sample.thread, sample.turn) != edge[:2]
                ):
                    continue
                seen = edge
                if sample.kind == "message" and sample.used_tokens >= MIN_TOKENS:
                    armed = sample
            if not armed or armed.cache_expires_at_ms is None:
                continue
            remaining = armed.cache_expires_at_ms / 1000 - time()
            if remaining > 120:
                delay = remaining - 120
                continue
            source, armed = armed, None
            if remaining > 0:
                action = uuid5(
                    UUID(worker.conversation.public), f"idle-compact:{source.thread}:{source.turn}"
                )
                await worker.compact_sample(source, str(action), before_expiry=True)
        except (AgentRuntimeDefect, AgentRuntimeError, OSError, ValueError, sqlite3.Error) as error:
            # An optional compaction never tears down the conversation or repeats a request.
            logging.getLogger(__name__).warning("idle compaction skipped: %s", type(error).__name__)
            seen, armed = edge, None
