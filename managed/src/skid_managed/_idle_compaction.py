"""Claude's context measurements and the host's idle compaction preference.

The usage calculation and 200k/70-minute return rule follow T3 v0.1.13,
packages/client-runtime/src/state/contextWindow.ts and ClaudeAdapterV2.ts.
"""

from __future__ import annotations

import fcntl
import json
import time
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from typing import Any, Literal

from ._action_forms import field, form
from ._worker_review import replace_file

Mode = Literal["off", "onReturn", "beforeCacheExpires"]
MODES: tuple[Mode, ...] = ("off", "onReturn", "beforeCacheExpires")
MIN_TOKENS = 200_000
RETURN_TTL_MS = 70 * 60_000
OPERATION = "settings.idle_compaction"


@dataclass(frozen=True, slots=True)
class ModeSetting:
    environment_default: Mode = "onReturn"
    profile_override: Mode | None = None

    @property
    def effective(self) -> Mode:
        return self.profile_override or self.environment_default

    def action(self, thread: str) -> dict[str, Any]:
        return {
            "operation": OPERATION,
            "label": "Idle compaction",
            "target": thread,
            "current": f"{self.effective} ({'profile' if self.profile_override else 'host default'})",
            "forms": [
                form(
                    field(
                        "scope",
                        "Apply to",
                        "choice",
                        required=True,
                        choices=("profile", "environment"),
                    ),
                    field(
                        "mode",
                        "When to compact",
                        "choice",
                        required=True,
                        dependsOn="scope",
                        choicesBy={"profile": ("default", *MODES), "environment": MODES},
                    ),
                )
            ],
        }


def _settings(results: Path) -> dict[str, Any]:
    try:
        return json.loads((results / "idle-compaction.json").read_bytes())
    except FileNotFoundError:
        return {}


def read_mode(results: Path, environment: str, profile: str, account: str) -> ModeSetting:
    state = _settings(results).get(environment, {})
    default = state.get("mode", "onReturn")
    override = state.get("profiles", {}).get(profile, {}).get(account)
    if default not in MODES or override is not None and override not in MODES:
        raise ValueError("invalid idle compaction setting")
    return ModeSetting(default, override)


def write_mode(
    results: Path, environment: str, profile: str, account: str, scope: str, mode: str
) -> None:
    if not (environment and profile and account) or scope not in ("environment", "profile"):
        raise ValueError("invalid idle compaction scope")
    if mode not in MODES and not (scope == "profile" and mode == "default"):
        raise ValueError("invalid idle compaction mode")
    with (results / "idle-compaction.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        data = _settings(results)
        state = data.setdefault(environment, {})
        if scope == "environment":
            state["mode"] = mode
        else:
            accounts = state.setdefault("profiles", {}).setdefault(profile, {})
            if mode == "default":
                accounts.pop(account, None)
            else:
                accounts[account] = mode
        replace_file(results / "idle-compaction.json", json.dumps(data).encode())


@dataclass(frozen=True, slots=True)
class ClaudeContextSample:
    thread: str
    turn: str
    item: str
    used_tokens: int
    updated_at_ms: int
    cache_ttl_ms: int | None
    cache_expires_at_ms: int | None
    kind: Literal["message", "compaction"]
    completed: bool

    def stale(self, now_ms: int | None = None) -> bool:
        now = time.time_ns() // 1_000_000 if now_ms is None else now_ms
        return self.used_tokens >= MIN_TOKENS and now - self.updated_at_ms >= (
            self.cache_ttl_ms or RETURN_TTL_MS
        )

    def offer(self) -> dict[str, Any]:
        return {
            "item": self.item,
            "turn": self.turn,
            "usedTokens": self.used_tokens,
            "updatedAt": datetime.fromtimestamp(self.updated_at_ms / 1000, UTC).isoformat(),
        }


def context_sample(
    thread: str,
    addr: dict[str, Any],
    row: dict[str, Any],
    completed: bool,
    request_start: tuple[str, str, int] | None = None,
) -> ClaudeContextSample | None:
    raw_timestamp = row.get("timestamp")
    if not isinstance(raw_timestamp, str):
        return None
    try:
        stamp = datetime.fromisoformat(raw_timestamp)
        if stamp.tzinfo is None:
            return None
        updated = int(stamp.timestamp() * 1000)
    except (OSError, OverflowError, ValueError):
        return None
    if addr.get("compaction"):
        after = (row.get("compactMetadata") or {}).get("postTokens")
        if type(after) is not int or after < 0:
            return None
        return ClaudeContextSample(
            thread, addr["turn"], addr["uuid"], after, updated, None, None, "compaction", True
        )
    msg = row.get("message") or {}
    if msg.get("model") == "<synthetic>" or row.get("isApiErrorMessage"):
        return None
    usage = msg.get("usage")
    if not isinstance(usage, dict):
        return None
    # Advisor iterations share a context. Only the final message iteration measures it.
    sample = next(
        (
            v
            for v in reversed(usage.get("iterations") or [])
            if isinstance(v, dict) and v.get("type") == "message"
        ),
        usage,
    )

    def count(source: dict[str, Any], name: str) -> int:
        value = source.get(name)
        return value if type(value) is int and value >= 0 else 0

    used = sum(
        count(sample, k)
        for k in ("input_tokens", "cache_creation_input_tokens", "cache_read_input_tokens")
    )
    if not used:
        return None
    creation = usage.get("cache_creation") or {}
    ttl = None
    if isinstance(creation, dict):
        if count(creation, "ephemeral_1h_input_tokens"):
            ttl = 60 * 60_000
        elif count(creation, "ephemeral_5m_input_tokens"):
            ttl = 5 * 60_000
    expiry = None
    if ttl and request_start and request_start[:2] == (addr["turn"], msg.get("id")):
        expiry = request_start[2] + ttl
    return ClaudeContextSample(
        thread,
        addr["turn"],
        addr["uuid"],
        used + count(sample, "output_tokens"),
        updated,
        ttl,
        expiry,
        "message",
        completed,
    )
