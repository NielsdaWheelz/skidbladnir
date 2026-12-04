"""The provider turn limit is measured in UTF-16 code units."""

BRIEF_BYTES = 32 * 1024
PROMPT_LIMIT = 120_000
# Escaped source anchors, citation text and the expanded prompt travel together.
PROMPT_WIRE_LIMIT = 3 * 6 * PROMPT_LIMIT + 65_536
# A private command can carry the admitted input and its original editable source.
PROMPT_WORKER_WIRE_LIMIT = 2 * PROMPT_WIRE_LIMIT + 65_536
# A returned delivery may additionally carry its original editable segments.
PROMPT_RESPONSE_LIMIT = 5 * 6 * PROMPT_LIMIT + 65_536

# ECMAScript WhiteSpace and LineTerminator.
_SPACE = (
    "\t\n\v\f\r \u00a0\u1680\u2000\u2001\u2002\u2003\u2004"
    "\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000\ufeff"
)


def trim_prompt(text: str) -> str:
    return text.strip(_SPACE)


def composer_command(text: str) -> tuple[str, str]:
    text = trim_prompt(text)
    if not text.startswith("/"):
        return "", ""
    for index, character in enumerate(text):
        if character in _SPACE:
            return text[:index], trim_prompt(text[index:])
    return text, ""


def valid_prompt(text: str) -> bool:
    try:
        return bool(text) and "\0" not in text and len(text.encode("utf-16-le")) <= 2 * PROMPT_LIMIT
    except UnicodeEncodeError:
        return False


def compact_instructions(text: str) -> str | None:
    name, argument = composer_command(text)
    return argument if name.casefold() == "/compact" else None


def valid_brief(brief: str, automatic: str | None = None) -> bool:
    if not automatic:
        return valid_prompt(trim_prompt(brief))
    if automatic == "worktree-continuation":
        return valid_prompt(brief)
    return bool(brief) and "\0" not in brief and len(brief.encode("utf-8")) <= BRIEF_BYTES
