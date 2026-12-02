"""Thread-picker ranking adapted from T3 v0.1.13 paletteSearch.ts (MIT)."""

from __future__ import annotations

import math
import re
import unicodedata
from functools import lru_cache
from typing import Any

_FILLER = frozenset("a an and for in of on the to with".split())
_QUOTES = "'`‘’“”\""
_FOLD = str.maketrans("ς‘’łøđðħı", "σ''loddhi")


def _fold(text: str) -> str:
    result = []
    for char in text:
        folded = (
            "".join(
                c
                for c in unicodedata.normalize("NFKD", char)
                if not unicodedata.category(c).startswith("M")
            )
            .lower()
            .translate(_FOLD)
        )
        result.append(folded if len(folded) == 1 else char.lower())
    return "".join(result)


def _cjk(char: str) -> bool:
    return (
        "\u3040" <= char <= "\u30ff"
        or "\u3400" <= char <= "\u4dbf"
        or "\u4e00" <= char <= "\u9fff"
        or "\uf900" <= char <= "\ufaff"
    )


@lru_cache(maxsize=1024)
def _field(raw: str) -> tuple[str, tuple[int, ...]]:
    starts = []
    for i, c in enumerate(raw):
        prev = raw[i - 1] if i else ""
        if not (c.isalnum() or unicodedata.category(c) == "So"):
            continue
        if i >= 2 and prev in "'’" and raw[i - 2].isalnum():
            continue
        mark = (
            bool(prev)
            and unicodedata.category(prev) in ("Mn", "Mc")
            and not "\ufe00" <= prev <= "\ufe0f"
        )
        spaceless = (
            "\u0e00" <= c <= "\u0eff" or "\u1000" <= c <= "\u109f" or "\u1780" <= c <= "\u17ff"
        )
        continuation = prev.isalnum() or mark and c.isalnum() and not spaceless
        if (
            not continuation
            or prev.islower()
            and c.isupper()
            or prev.isupper()
            and c.isupper()
            and raw[i + 1 : i + 2].islower()
            or prev.isnumeric() != c.isnumeric()
            or _cjk(c)
        ):
            starts.append(i)
    return _fold(raw), tuple(starts)


def _one_edit(left: str, right: str, swap_only: bool) -> bool:
    if abs(len(left) - len(right)) > (0 if swap_only else 1):
        return False
    i = next(
        (i for i, (a, b) in enumerate(zip(left, right, strict=False)) if a != b),
        min(len(left), len(right)),
    )
    a, b = left[i:], right[i:]
    swapped = len(a) >= 2 and len(b) >= 2 and a[:2] == b[:2][::-1] and a[2:] == b[2:]
    return swapped or not swap_only and (a == b or a[1:] == b[1:] or a[1:] == b or a == b[1:])


def _token(raw: str, token: str, typos: bool, primary: bool) -> float:
    value, starts = _field(raw)
    own_boundary = not token[0].isalnum() and unicodedata.category(token[0]) != "So"
    best = 0.0
    i = value.find(token)
    while i >= 0:
        end = i + len(token)
        if i in starts or own_boundary:
            if end == len(value) or end in starts or not value[end].isalnum():
                return 1.0
            run = end
            while run < len(value) and value[run].isalnum():
                run += 1
            best = max(best, 0.7 + 0.2 * len(token) / (run - i))
        elif primary and len(token) >= 4:
            best = max(best, 0.3)
        i = value.find(token, i + 1)
    if best > 0.3:
        return best
    words = []
    for start in starts:
        end = start + 1
        while end < len(value) and end not in starts and value[end].isalnum():
            end += 1
        words.append(value[start:end])
    if primary:
        for idx, word in enumerate(words):
            if not token.startswith(word):
                continue
            rest = token[len(word) :]
            for pos in range(idx + 1, len(words)):
                if not rest:
                    break
                word = words[pos]
                if word.startswith(rest) and (
                    len(rest) == len(word)
                    or len(rest) >= 3
                    or idx == 0
                    or all(len(w) >= 3 for w in words[idx:pos])
                ):
                    return 0.6
                if not rest.startswith(word):
                    break
                rest = rest[len(word) :]
    if not typos or len(token) < 3 or not any(c.isalpha() for c in token):
        return best
    for start in starts:
        if value[start] != token[0] and not (
            len(token) > 3 and value[start : start + 2] == token[:2][::-1]
        ):
            continue
        end = start + 1
        while end < len(value) and value[end].isalnum():
            end += 1
        word = value[start:end]
        lengths = (
            [len(token), len(token) + 1]
            if len(token) <= 4
            else [len(token), len(token) - 1, len(token) + 1]
        )
        if any(
            n <= len(word) and _one_edit(token, word[:n], len(token) <= 4 and n == len(token))
            for n in lengths
        ):
            return 0.45
    return best


def _score(
    row: dict[str, Any], words: str, exact: bool, typos: bool, now: float
) -> dict[str, Any] | None:
    title = row["title"]
    fields = [(title, 1.0)]
    if branch := row.get("branch"):
        fields.append((re.sub(r"^(?:t3code/|t3/|t3-(?=[\da-f]{8}$))", "", branch), 0.6))
    for pr in row.get("pullRequests", ()):
        fields.append((f"#{pr['number']}", 1.0))
        if pr.get("title"):
            fields.append((pr["title"], 0.5))
    query = re.sub(r"^(?:pr|pull request|pull)\s*(?=#?\d)|^#\s*", "", words)
    query = re.sub(r"^(?:t3code/|t3/|t3-(?=[\da-f]{8}$))", "", query)
    query = re.sub(r"(^| )t3-(?=[0-9a-f]{1,8}(?: |$))", r"\1", query)
    tokens = query.split()
    if not tokens:
        return None
    primary = _field(title)[0]
    quality = 0.0
    whole, strong = False, True
    if exact:
        pattern = r"[\u0300-\u036f]*\s+".join(map(re.escape, tokens))
        for value, weight in fields:
            text, starts = _field(value)
            for match in re.finditer(pattern, text):
                if (match.start() in starts or not query[0].isalnum()) and (
                    match.end() == len(text)
                    or match.end() in starts
                    or not text[match.end()].isalnum()
                ):
                    bonus = (
                        0.5
                        if value == title and match.span() == (0, len(primary))
                        else 0.25
                        if value == title and len(tokens) > 1
                        else 0.0
                    )
                    quality = max(quality, weight + bonus)
                    whole |= weight == 1.0
    else:
        scores = []
        whole = any(token not in _FILLER for token in tokens)
        primary_hit = False
        for tok in tokens:
            found = [_token(value, tok, typos, i == 0) for i, (value, _) in enumerate(fields)]
            best = max(match * weight for match, (_, weight) in zip(found, fields, strict=True))
            if not best:
                if tok in _FILLER and any(word not in _FILLER for word in tokens):
                    continue
                break
            if tok not in _FILLER:
                whole &= len(tok) >= 3 and best >= 1.0
            primary_hit |= bool(found[0])
            strong &= max(found) >= 0.7
            scores.append(best)
        else:
            if scores and (
                primary_hit
                or len(tokens) == 1
                or any(
                    all(_token(v, t, typos, True) for t in tokens if t not in _FILLER)
                    for v, _ in fields[1:]
                )
            ):
                quality = sum(scores) / len(scores)
                quality += (
                    0.5 if primary == query else 0.25 if len(tokens) > 1 and query in primary else 0
                )
    if not quality:
        if len(words) < 8:
            return None
        ref = row["thread"].lower()
        at = ref.find(words)
        if any(c.isnumeric() for c in words):
            matches_id = (
                at >= 0 and not ref[at + len(words) : at + len(words) + 1].isnumeric()
            ) or (words.startswith(ref) and not words[len(ref) : len(ref) + 1].isnumeric())
        else:
            matches_id = at == 0
        if not matches_id:
            return None
        quality, whole, strong = 0.6, False, True
    recency = math.exp2(-max(0.0, now - row["updated"]) / (14 * 86400))
    return {
        "class": 3 if quality >= 1.5 else 2 if quality >= 0.7 else 1 if quality >= 0.4 else 0,
        "whole": whole,
        "strong": strong,
        "score": quality * (1 + recency),
    }


def matches(query: str, rows: list[dict], now: float) -> tuple[dict, dict, bool]:
    trimmed = query.strip()
    exact = len(trimmed) > 2 and trimmed[0] in '"“”' and trimmed[-1] in '"“”'
    words = " ".join(
        _fold(unicodedata.normalize("NFC", trimmed.strip(_QUOTES + " \r\n\t"))).split()
    )
    if not words:
        return {}, {}, False

    def ranked(typos: bool) -> tuple[dict, bool]:
        found = [
            (row["thread"], score)
            for row in rows
            if (score := _score(row, words, exact, typos, now))
        ]
        found.sort(
            key=lambda entry: (entry[1]["class"], entry[1]["whole"], entry[1]["score"]),
            reverse=True,
        )
        return dict(found[:5]), any(score["strong"] for _, score in found)

    exact_matches, strong = ranked(False)
    loose_matches, _ = ranked(True)
    return exact_matches, loose_matches, strong
