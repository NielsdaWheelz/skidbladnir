"""Redact secrets in bounded native provider diagnostics."""

import re

_SECRET_PATTERNS: tuple[tuple[re.Pattern[str], str], ...] = (
    (re.compile(r"\bsk-[A-Za-z0-9_-]{10,}\b"), "...redacted"),
    (re.compile(r"\bAIza[A-Za-z0-9_-]{20,}\b"), "...redacted"),
    (
        re.compile(r"\bBearer\s+[A-Za-z0-9._~+/=-]{10,}\b", re.IGNORECASE),
        "Bearer ...redacted",
    ),
    (
        re.compile(
            r"(?i)([?&](?:api[_-]?key|key|token|secret|access[_-]?token|"
            r"refresh[_-]?token|client[_-]?secret)=)[^&#\s]+"
        ),
        r"\1...redacted",
    ),
    (
        re.compile(
            r"(?i)(\"(?:api[_-]?key|x[_-]?api[_-]?key|key|token|secret|"
            r"authorization|access[_-]?token|refresh[_-]?token|client[_-]?secret)\""
            r"\s*:\s*\")[^\"]+(\")"
        ),
        r"\1...redacted\2",
    ),
    (
        re.compile(
            r"(?i)(\\\"(?:api[_-]?key|x[_-]?api[_-]?key|key|token|secret|"
            r"authorization|access[_-]?token|refresh[_-]?token|client[_-]?secret)\\\""
            r"\s*:\s*\\\")[^\\\"]+(\\\")"
        ),
        r"\1...redacted\2",
    ),
    (
        re.compile(
            r"(?i)\b(api[_-]?key|x[_-]?api[_-]?key|key|token|secret|"
            r"authorization|access[_-]?token|refresh[_-]?token|client[_-]?secret)"
            r"\s*[:=]\s*[A-Za-z0-9._~+/=-]{8,}"
        ),
        r"\1=...redacted",
    ),
)


def sanitize_provider_text(text: str, *, limit: int = 500) -> str:
    snippet = (text or "").strip()[:limit]
    for pattern, replacement in _SECRET_PATTERNS:
        snippet = pattern.sub(replacement, snippet)
    return snippet
