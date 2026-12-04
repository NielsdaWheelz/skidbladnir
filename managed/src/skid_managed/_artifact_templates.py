"""Editable prompt offers from artifact-template leaf directives in assistant Markdown."""

from __future__ import annotations

import re
from html import unescape

from markdown_it import MarkdownIt
from markdown_it.rules_block import StateBlock

_MARKER = "::artifact-template"
_ATTRIBUTE = re.compile(r"""[ \t]+|([\w:-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\s"'={}`<>]+)))?""")
_ABSOLUTE = re.compile(r"^/(?!/)|^[a-zA-Z]:[\\/]|^\\\\[^\\]+\\[^\\]+|^//[^/]+/[^/]+")
_PROMPTS = {
    "document": "Create a document using this {} about…",
    "presentation": "Create a presentation using the {} template about…",
    "spreadsheet": "Create a spreadsheet using this {} about…",
    "site": "Create a Site using this {} about…",
    "google-docs": "Create a Google Doc using this {} about…",
    "google-slides": "Create a Google Slides presentation using this {} about…",
    "google-sheets": "Create a Google Sheet using this {} about…",
    "image": "Create an image using this {} of…",
    "email": "Draft an email using this {} about…",
    "slack": "Draft a Slack message using this {} about…",
}


def _template(state: StateBlock, start: int, end: int, silent: bool) -> bool:
    if state.is_code_block(start):
        return False
    line = state.src[state.bMarks[start] + state.tShift[start] : state.eMarks[start]].rstrip(" \t")
    if not line.startswith(_MARKER) or not line.endswith("}"):
        return False
    at = len(_MARKER)
    if line[at : at + 1] == "[":
        # A leaf may carry an inline label. The card uses display_name.
        depth = 1
        at += 1
        while at < len(line) and depth:
            char = line[at]
            at += 1
            if char == "\\":
                at += 1
            elif char == "[":
                depth += 1
            elif char == "]":
                depth -= 1
    if line[at : at + 1] != "{":
        return False
    at += 1
    attrs = {}
    while at < len(line) - 1:
        match = _ATTRIBUTE.match(line, at, len(line) - 1)
        if not match:
            return False
        at = match.end()
        key = match[1]
        if key:
            attrs.setdefault(key, unescape(next((v for v in match.groups()[1:] if v is not None), "")))
            if at < len(line) - 1 and line[at] not in " \t":
                return False
    label = attrs.get("display_name", "").strip()
    skill = attrs.get("skill_name", "")
    prompt = _PROMPTS.get(attrs.get("artifact_kind", ""))
    if not (label and prompt and skill.startswith("artifact-template-")
            and _ABSOLUTE.match(attrs.get("skill_directory", ""))
            and attrs.get("gallery_kind") in (None, "imagegen", "product-design")):
        return False
    if not silent:
        state.push("artifact_template", "", 0)
        state.env["templates"].append({"label": label, "text": prompt.format("$" + skill)})
        state.line = start + 1
    return True


_MARKDOWN = MarkdownIt("commonmark")
_MARKDOWN.block.ruler.before("paragraph", "artifact_template", _template, {"alt": ["paragraph", "reference", "blockquote"]})


def template_offers(markdown: str) -> list[dict[str, str]]:
    if _MARKER not in markdown:
        return []
    offers: list[dict[str, str]] = []
    _MARKDOWN.parse(markdown, {"templates": offers})
    return offers
