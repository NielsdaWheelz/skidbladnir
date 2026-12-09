"""Read a pinned projection of one saved app, using its own admission order."""

import base64
import binascii
import hashlib
import json
from collections import deque
from contextlib import closing
from functools import lru_cache

from ._app_history import _path, message_id, open_history
from ._portable_handoff import transfer_body
from ._question_history import QuestionFiles

# Ten worst-case JSON-escaped body slices fit the catalog wire limit.
_BODY_BYTES = 3072
_PAGE_ROWS = 10


def _json(value):
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"), sort_keys=True).encode()


def _cursor(value):
    return base64.urlsafe_b64encode(_json(value)).rstrip(b"=").decode()


def read(results, binding, request):
    saved = request["conversation"]
    identity = saved["conversation"]
    if binding["account"] != identity["account"] or binding["provider"].lower() != identity["provider"].lower():
        return {"kind": "gap", "reason": "saved_account_changed"}
    with closing(open_history(_path(results, identity["thread"]))) as db:
        db.execute("BEGIN")
        if db.execute("SELECT environment,thread FROM app").fetchall() != [(binding["environment"], identity["thread"])]:
            return {"kind": "gap", "reason": "saved_owner_changed"}
        @lru_cache(maxsize=16)
        def questions(account, native):
            return QuestionFiles(results, account).history(native)
        return page(db, saved, request["scope"], request["view"], request.get("cursor", ""), questions)


def page(db, saved, grant, view, cursor, questions):
    # Rechecking the visible prefix permits append-only progress without retaining a second history.
    scope = hashlib.sha256(_json([1, saved, grant, view])).hexdigest()
    high = db.execute("SELECT coalesce(max(sequence),0) FROM messages").fetchone()[0]
    direction, pos, offset, expected = "older", high + 1, 0, ""
    if cursor:
        try:
            fields = json.loads(base64.urlsafe_b64decode(cursor + "=" * (-len(cursor) % 4)))
            owner, high, expected, direction, pos, offset = fields
            if (owner != scope or _cursor(fields) != cursor or type(high) is not int or not 0 < high < 2**63
                or type(pos) is not int or not 0 < pos <= high or type(offset) is not int or offset < 0
                or direction not in ("older", "newer", "body") or bool(offset) != (direction == "body")
                or not isinstance(expected, str) or len(expected) != 64):
                raise ValueError
        except (ValueError, TypeError, binascii.Error):
            return {"kind": "gap", "reason": "cursor_scope_or_position_changed"}
    digest = hashlib.sha256()
    candidates = deque(maxlen=_PAGE_ROWS)
    first, last = None, None
    app = saved["conversation"]["thread"]
    rows = db.execute(
        """SELECT m.sequence,m.role,m.kind,coalesce(a.body,m.body),a.action,s.provider,s.account,s.native,
                  m.turn,m.item,m.origin,f.public_id,m.source,
                  EXISTS(SELECT 1 FROM messages prompt WHERE prompt.session=m.session AND prompt.turn=m.turn AND prompt.role='user'
                        AND json_extract(prompt.source,'$.reviewTurn.id')=m.turn AND json_extract(prompt.source,'$.reviewTurn.state')='done')
           FROM messages m JOIN sessions s ON s.id=m.session
           LEFT JOIN authored a ON m.role='user' AND a.session=m.session AND a.turn=m.turn AND a.item=m.item
           LEFT JOIN fork_items f ON f.sequence=m.sequence
           WHERE m.sequence<=? AND (? OR m.role IN ('user','assistant')) AND m.origin<>'child'
             AND NOT (coalesce(json_extract(m.source,'$.displayOnly'),0) OR coalesce(json_extract(m.source,'$.exportOnly'),0))
           ORDER BY m.sequence""", (high, view == "activity"))
    for seq, role, kind, text, action, provider, account, native, turn, item, origin, inherited, raw, turn_done in rows:
        if origin == "question" and item not in questions(account, native):
            continue
        source = json.loads(raw)
        ident = inherited or (item if origin == "question" else message_id(app, action, provider, account, native, turn, item))
        row = {"itemRef": ident}
        if turn:
            row["turn"] = turn
        # Before itemComplete, live assistant text entered on Codex item/completed or a
        # whole Claude content slot. Require the original turn's terminal fact as well.
        legacy_complete = ("itemComplete" not in source and origin == "live" and turn_done
                           and (provider, kind) in {("codex", "agentMessage"), ("claude", "assistant")}
                           and not source.get("detail")
                           and (source.get("kind"), source.get("thread"), source.get("turn"),
                                source.get("item"), source.get("itemKind")) == ("item", native, turn, item, kind))
        complete = bool(action or source.get("cutoff") or source.get("itemComplete") is True or legacy_complete)
        projected = transfer_body(kind, role, text)
        if projected is None:
            row.update(kind="omitted", reason="activity_body_withheld")
        elif role == "activity" and not complete:
            row.update(kind="omitted", reason="activity_in_progress")
        elif role == "activity":
            row.update(kind="step", allowedKind=kind, body=projected)
        elif origin == "fork" and not (source.get("orchestrationOrigin") or source.get("orchestrationSourceApp")):
            row.update(kind="omitted", reason="original_conversation_unknown")
        else:
            original = {**saved, "conversation": {"thread": source.get("orchestrationSourceApp", app),
                        "account": account, "provider": (saved["conversation"]["provider"]
                        if saved["conversation"]["provider"].lower() == provider.lower() else provider)}}
            provenance = source.get("orchestrationOrigin") or {"conversation": original}
            row.update(kind="message", origin=provenance, role=role, body=projected if complete else "")
            if not complete:
                row["streaming"] = True
        content = row.pop("body", None)
        raw_body = content.encode() if content is not None else b""
        digest.update(_json([seq, row, hashlib.sha256(raw_body).hexdigest()]))
        first = seq if first is None else first
        last = seq
        selected = (direction == "older" and seq < pos or direction == "newer" and seq > pos and len(candidates) < _PAGE_ROWS
                    or direction == "body" and seq == pos)
        if selected:
            start = offset if direction == "body" else 0
            if start and (start >= len(raw_body) or raw_body[start] & 0xC0 == 0x80 or row.get("streaming")):
                return {"kind": "gap", "reason": "item_revision_changed"}
            if content is not None:
                # Decode from a verified codepoint boundary; at most three trailing bytes belong to the next slice.
                row["body"] = raw_body[start:start + _BODY_BYTES].decode("utf-8", "ignore")
            end = start + len(row.get("body", "").encode())
            candidates.append((seq, row, end if end < len(raw_body) else 0))
    actual = digest.hexdigest()
    if cursor and (actual != expected or not candidates):
        return {"kind": "gap", "reason": "saved_projection_changed"}
    def token(way, number, start=0):
        return _cursor([scope, high, actual, way, number, start])
    # A page exposes one body continuation. Stop at the first long item in the requested direction.
    chosen = []
    for entry in reversed(candidates) if direction == "older" else candidates:
        chosen.append(entry)
        if entry[2]:
            break
    if direction == "older":
        chosen.reverse()
    result = {"kind": "items", "rows": [r for _, r, _ in chosen]}
    if chosen:
        if chosen[0][0] != first:
            result["older"] = token("older", chosen[0][0])
        if chosen[-1][0] != last:
            result["newer"] = token("newer", chosen[-1][0])
        for seq, _, next_byte in chosen:
            if next_byte:
                result["itemNext"] = token("body", seq, next_byte)
    return result
