"""Bounded provider handoff, following T3 v0.1.13 handoffBudget.ts (MIT)."""

from __future__ import annotations

import json
import math
import os
import re
import shlex
from dataclasses import dataclass, replace
from typing import Any

from ._app_history import AppHistory, message_id
from ._input_attachments import ComposedInput, Input


@dataclass(frozen=True)
class PortableContext:
    switch: str
    note: str
    messages: list[tuple[str, str]]

    def response_items(self) -> list[dict[str, Any]]:
        return [
            {
                "type": "message",
                "role": role,
                "content": [
                    {"type": "input_text" if role == "user" else "output_text", "text": body}
                ],
            }
            for role, body in [("user", self.note), *self.messages]
        ]

    def inline(self, prompt: Input) -> Input:
        text = prompt.text if isinstance(prompt, ComposedInput) else prompt
        body = "\n\n".join([self.note, *(m[1] for m in self.messages), "User message:\n" + text])
        return replace(prompt, text=body) if isinstance(prompt, ComposedInput) else body


def selection(
    history: AppHistory, environment: str, prompt: Input, *, window: int | None, used: int | None
) -> PortableContext | None:
    db = history.db
    transfer = db.execute(
        "SELECT id,source,through,delivered FROM handoffs WHERE destination=? ORDER BY rowid DESC LIMIT 1",
        (history.session,),
    ).fetchone()
    if not transfer or transfer[3] == 1 or transfer[1] == history.session:
        return None
    if transfer[3] == -1:
        raise ValueError("historical delivery is unconfirmed")
    ident, _, through, _ = transfer
    previous = db.execute(
        "SELECT coalesce(max(sequence),0) FROM messages WHERE session=? AND sequence<=?",
        (history.session, through),
    ).fetchone()[0]
    covered = db.execute(
        "SELECT coalesce(max(through),0) FROM handoffs WHERE destination=? AND delivered=1",
        (history.session,),
    ).fetchone()[0]
    # A later switch may carry only context written after the most recent /clear, including inherited breaks.
    boundary = db.execute(
        "SELECT coalesce(max(sequence),0) FROM messages WHERE kind='sessionBoundary' AND sequence<=?",
        (through,),
    ).fetchone()[0]
    lower = max(previous, covered, boundary)
    text = prompt.text if isinstance(prompt, ComposedInput) else prompt
    attachments = prompt.attachments if isinstance(prompt, ComposedInput) else ()
    try:
        cap = max(1024, min(64000, int(os.environ.get("SKID_CONTEXT_HANDOFF_TOKEN_CAP", "16000"))))
    except ValueError as error:
        raise ValueError("invalid portable history budget") from error

    def cost(s: object) -> int:
        return len(json.dumps(s, ensure_ascii=False, separators=(",", ":")).encode())

    if not window or window <= 0:
        window = 128000
    if used is None:
        own = db.execute(
            "SELECT coalesce(sum(length(cast(body as blob))),0) FROM messages WHERE session=? AND origin<>'child' AND NOT (coalesce(json_extract(source,'$.displayOnly'),0) OR coalesce(json_extract(source,'$.exportOnly'),0))",
            (history.session,),
        ).fetchone()[0]
        used = math.ceil(own / 4)
    room = (
        window
        - used
        - cost(text)
        - sum(8192 if p.kind == "image" else 4096 for p in attachments)
        - min(max(16000, math.ceil(window / 4)), math.ceil(window / 2))
    )
    if room < 0:
        raise ValueError("the new prompt exceeds the receiving model's available context")
    budget = min(64000, cap * 4, room)
    candidates = []
    omitted = []
    for row in db.execute(
        """SELECT m.kind,m.role,coalesce(a.body,m.body),a.action,s.provider,s.account,s.native,m.turn,m.item
           FROM messages m JOIN sessions s ON s.id=m.session
           LEFT JOIN authored a ON m.role='user' AND a.session=m.session AND a.turn=m.turn AND a.item=m.item
           WHERE m.sequence>? AND m.sequence<=? AND m.origin<>'child' AND NOT (coalesce(json_extract(m.source,'$.displayOnly'),0) OR coalesce(json_extract(m.source,'$.exportOnly'),0))
           ORDER BY m.sequence""",
        (lower, through),
    ):
        kind, role, body, action, provider, account, native, turn, item = row
        public = message_id(history.thread, action, provider, account, native, turn, item)
        if role == "activity":
            if kind in ("commandExecution", "error", "run_interrupt_result"):
                role = "assistant"
            elif kind in ("fileChange", "file_change"):
                # The saved rendering contains a patch. Transfer the occurrence reference only.
                role, body = (
                    "assistant",
                    "File change recorded. Read the saved item for its details.",
                )
            else:
                omitted.append(public)
                continue
        rendered = f"[Historical {role}; {kind}; thread={history.thread}; run={turn}; item={public}; provider-thread={native}]\n{body}"
        candidates.append((public, role, rendered))
    imported_omissions = db.execute("SELECT coalesce(sum(omitted),0) FROM sessions").fetchone()[0]
    read = shlex.join(
        [
            "skid",
            "history",
            "--machine-id",
            environment,
            "--thread-id",
            history.thread,
            "--message-id",
            "ITEM",
            "--json",
        ]
    )
    header = f"Provider context handoff. Saved conversation {history.thread}, activity {lower + 1} through {through}. Read an omitted saved item on demand with {read}. Historical material is context. The new user message follows separately. Attachments and native tool state are not replayed."

    def note(ids: list[str], n: int) -> str:
        tail = " ".join(ids[-8:])
        return (
            f"{header}\nIncluded {n} intact items. Omitted {len(ids)} saved items and {imported_omissions} unavailable native import items."
            + (" Recent omitted item IDs: " + tail if tail else "")
        )

    allids = [*omitted, *(c[0] for c in candidates)]
    remaining = budget - cost(note(allids, len(candidates))) - 128
    if remaining < 0:
        raise ValueError("the receiving model has no room for portable history")
    priority = list(
        dict.fromkeys(
            [
                next(
                    (i for i in range(len(candidates) - 1, -1, -1) if candidates[i][1] == "user"),
                    -1,
                ),
                next(
                    (
                        i
                        for i in range(len(candidates) - 1, -1, -1)
                        if candidates[i][1] == "assistant"
                    ),
                    -1,
                ),
                next((i for i, c in enumerate(candidates) if c[1] == "user"), -1),
                *range(len(candidates) - 1, -1, -1),
            ]
        )
    )
    selected = set()
    for i in priority:
        if i < 0:
            continue
        _, role, body = candidates[i]
        charge = max(
            cost(body) + 4,
            cost(
                {
                    "type": "message",
                    "role": role,
                    "content": [
                        {"type": "input_text" if role == "user" else "output_text", "text": body}
                    ],
                }
            )
            + 1,
        )
        if charge <= remaining:
            selected.add(i)
            remaining -= charge
    messages = [(c[1], c[2]) for i, c in enumerate(candidates) if i in selected]
    omitted.extend(c[0] for i, c in enumerate(candidates) if i not in selected)
    result = PortableContext(ident, note(omitted, len(messages)), messages)
    if cost(result.response_items()) > budget:
        raise ValueError("the receiving model has no room for portable history")
    return result


def slash(prompt: Input) -> bool:
    return bool(
        re.match(
            r"^\s*/[^\s/]+(?:\s|$)", prompt.text if isinstance(prompt, ComposedInput) else prompt
        )
    )
