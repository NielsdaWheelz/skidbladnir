"""The provider turn limit is measured in UTF-16 code units."""

# ECMAScript WhiteSpace and LineTerminator, used by the pinned trimmed string schema.
PROMPT_LIMIT = 120_000


def trim_prompt(text: str) -> str:
    return text.strip(
        "\t\n\v\f\r \u00a0\u1680\u2000\u2001\u2002\u2003\u2004"
        "\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000\ufeff"
    )


def valid_prompt(text: str) -> bool:
    try:
        return bool(text) and "\0" not in text and len(text.encode("utf-16-le")) <= 2 * PROMPT_LIMIT
    except UnicodeEncodeError:
        return False
