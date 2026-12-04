"""Produce a passive local document from the selected working-file bytes."""

from __future__ import annotations

import base64
import csv
import io
import json
import subprocess
import sys
import tempfile
from html import escape
from html.parser import HTMLParser
from pathlib import Path
from urllib.parse import urlsplit

from markdown_it import MarkdownIt

TEXT_LIMIT = 1 << 20
ARCHIVE_LIMIT = 50 << 20
ENTRY_LIMIT = 10 << 20
IMAGE_TYPES = ("image/png", "image/jpeg", "image/gif", "image/webp")
CSS = """
:root{color-scheme:light dark;--paper:#faf9f6;--ink:#282d30;--muted:#586366;--line:#d2d6cd;--wash:#edf1ea}
@media(prefers-color-scheme:dark){:root{--paper:#202727;--ink:#f3efe3;--muted:#b6c3bd;--line:#56625b;--wash:#293430}}
*{box-sizing:border-box}body{margin:0 auto;max-width:72em;background:var(--paper);color:var(--ink);
font:16px/1.55 system-ui,sans-serif;padding:clamp(16px,4vw,48px);overflow-wrap:anywhere}
h1,h2,h3{line-height:1.22}h1{font-size:clamp(1.35em,4vw,2em);margin:0 0 1em}
h2,summary{font-size:1.2em;margin:1.4em 0 .5em}summary{cursor:pointer}
pre,code{font-family:ui-monospace,monospace}pre{white-space:pre-wrap;tab-size:4;margin:.5em 0 1em}
pre.code{border-inline-start:3px solid var(--line);padding:.7em 1em;background:var(--wash)}
tbody tr:nth-child(even){background:var(--wash)}th,td{text-align:start;vertical-align:top;padding:.35em .65em;border-bottom:1px solid var(--line)}
table{border-collapse:collapse;white-space:pre-wrap}.scroll{max-width:100%;overflow:auto}
nav{display:flex;align-items:center;gap:1em;flex-wrap:wrap;margin:0 0 1em}a{color:var(--ink);text-underline-offset:.18em}a:focus-visible{outline:2px solid currentColor;outline-offset:3px}small,figcaption{color:var(--muted)}img,svg{max-width:100%;height:auto}figure{margin:1em 0}
nav input[type=number]{width:5em}nav input,nav button{font:inherit;padding:.15em .35em}
"""
TAGS = set(
    "p div span h1 h2 h3 h4 h5 h6 br hr pre code em strong b i u sub sup blockquote ul ol li table thead tbody tr th td details summary figure figcaption dl dt dd".split()
)
HIDDEN = {"script", "style", "head", "iframe", "object", "template", "svg", "math"}
VOID = {"br", "hr"}


class PassiveHTML(HTMLParser):
    """Keep document structure, with no ambient URLs, style, forms or authored code."""

    def __init__(self, resources: list[dict[str, str]] | None = None) -> None:
        super().__init__(convert_charrefs=True)
        self.parts: list[str] = []
        self.hidden: list[str] = []
        self.resources = resources

    def handle_starttag(self, tag, attrs):
        if tag in HIDDEN:
            self.hidden.append(tag)
        if self.hidden:
            return
        if tag in TAGS:
            self.parts.append(f"<{tag}>")
        elif tag == "img":
            attr = dict(attrs)
            src = attr.get("src") or ""
            for mime in IMAGE_TYPES:
                if src.startswith(f"data:{mime};base64,"):
                    self.parts.append(image(mime, src.split(",", 1)[1], attr.get("alt") or ""))
                    return
            if self.resources is not None:
                try:
                    u = urlsplit(src)
                except ValueError:
                    u = None
                if u and u.path and not u.scheme and not u.netloc and not u.path.startswith("/"):
                    self.resources.append(
                        {"before": "".join(self.parts), "path": src, "alt": attr.get("alt") or ""}
                    )
                    self.parts.clear()
                    return
            if alt := attr.get("alt"):
                self.parts.append(escape(alt))

    def handle_endtag(self, tag):
        if self.hidden:
            if tag == self.hidden[-1]:
                self.hidden.pop()
            return
        if tag in TAGS and tag not in VOID:
            self.parts.append(f"</{tag}>")

    def handle_data(self, data):
        if not self.hidden:
            self.parts.append(escape(data))


def passive(html: str) -> str:
    parser = PassiveHTML()
    parser.feed(html)
    parser.close()
    return "".join(parser.parts)


def image(mime: str, source: str, alt: str = "") -> str:
    if len(source) > ENTRY_LIMIT * 4 // 3 or mime not in IMAGE_TYPES:
        return escape(alt)
    raw = base64.b64decode("".join(source.split()), validate=True)
    encoded = base64.b64encode(raw).decode("ascii")
    return f'<img alt="{escape(alt, quote=True)}" src="data:{mime};base64,{encoded}">'


def table(rows, *, header=False, limit=5000, columns=None, cell_length=None) -> str:
    clipped = False
    parts = ['<div class="scroll"><table>']
    for index, row in enumerate(rows):
        if index >= limit:
            clipped = True
            break
        if columns is not None and len(row) > columns:
            row = row[:columns]
            clipped = True
        if cell_length is not None:
            clipped |= any(len(str(value)) > cell_length for value in row)
            row = [str(value)[:cell_length] for value in row]
        cell = "th" if header and index == 0 else "td"
        parts.append(
            "<tr>" + "".join(f"<{cell}>{escape(str(value))}</{cell}>" for value in row) + "</tr>"
        )
    parts.append("</table></div>")
    if clipped:
        parts.append("<small>Table preview truncated.</small>")
    return "".join(parts)


def notebook(data: bytes) -> str:
    def text(value):
        return "".join(value) if isinstance(value, list) else value or ""

    md = MarkdownIt("commonmark", {"html": False})
    parts = []
    for cell in json.loads(data)["cells"]:
        source = text(cell.get("source"))
        if cell.get("cell_type") == "markdown":
            parts.append(passive(md.render(source)))
        else:
            count = cell.get("execution_count")
            if count is not None:
                parts.append(f"<small>In [{escape(str(count))}]</small>")
            parts.append(f'<pre class="code">{escape(source)}</pre>')
        for output in cell.get("outputs", []):
            bundle = output.get("data", {})
            if mime := next((mime for mime in IMAGE_TYPES if mime in bundle), None):
                parts.append(image(mime, text(bundle[mime]), "Saved output"))
            elif "text/html" in bundle:
                parts.append(passive(text(bundle["text/html"])))
            else:
                retained = text(bundle.get("text/plain") or output.get("text")) or "\n".join(
                    output.get("traceback", [])
                )
                if retained:
                    parts.append(f"<pre>{escape(retained)}</pre>")
    return "".join(parts)


def document(data: bytes, suffix: str) -> str:
    lib = Path(sys.executable).resolve().parent.parent / "libexec"
    with tempfile.NamedTemporaryFile() as original:
        original.write(data)
        original.flush()
        text = subprocess.run(
            [
                lib / "skid-workflow-node",
                "--max-old-space-size=192",
                lib / "skid-document-text.cjs",
                original.name,
                suffix,
                "file-preview",
            ],
            check=True,
            capture_output=True,
            timeout=15,
        ).stdout.decode("utf-8")
    parts: list[str] = []
    lines: list[str] = []

    def flush():
        if lines:
            if suffix in {".xlsx", ".ods"}:
                parts.append(table(line.split("\t") for line in lines))
            else:
                parts.append("<pre>" + escape("\n".join(lines)) + "</pre>")
            lines.clear()

    for line in text.splitlines():
        if line.startswith("## "):
            flush()
            parts.append("<h2>" + escape(line[3:]) + "</h2>")
        else:
            lines.append(line)
    flush()
    return "".join(parts)


def source_notice(size: int | None) -> str:
    original = f"{size:,} bytes" if size is not None else "this file"
    return f"<small>Showing the first 1 MiB of {original}.</small>"


def render_mermaid(source: str) -> tuple[str, bytes]:
    """Render complete, local Mermaid source in the packaged document reader."""
    data = source.encode()
    if len(data) > TEXT_LIMIT:
        return "limited", b""
    lib = Path(sys.executable).resolve().parent.parent / "libexec"
    bundle = lib / "skid-document-text.cjs"
    try:
        diagram = subprocess.run(
            [lib / "skid-workflow-node", "--permission", f"--allow-fs-read={bundle}",
             "--max-old-space-size=192", bundle, "-", "", "diagram-preview"],
            input=data, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=15,
        )
    except subprocess.TimeoutExpired:
        return "limited", b""
    except OSError:
        return "unavailable", b""
    if diagram.returncode == 0:
        return "rendered", diagram.stdout
    if diagram.returncode == 2:
        return "invalid", b""
    if diagram.returncode == 3 or diagram.returncode < 0:
        return "limited", b""
    return "unavailable", b""


def render_text(kind: str, name: str, text: str, clipped: bool, size: int | None = None) -> str:
    suffix = Path(name).suffix.lower()
    notice = source_notice(size) if clipped else ""
    if kind == "text":
        return notice + "<pre>" + escape(text) + "</pre>"
    if kind == "mermaid":
        if clipped:
            return notice + "<p>Open the source to inspect this diagram.</p>"
        status, rendered = render_mermaid(text)
        if status != "rendered":
            return "<p>Could not render this diagram. Open the source to inspect it.</p>"
        svg = base64.b64encode(rendered).decode("ascii")
        return f'<img alt="{escape(name)}" src="data:image/svg+xml;base64,{svg}">'
    if kind == "markdown":
        return notice + passive(
            MarkdownIt("commonmark", {"html": False}).enable("table").render(text)
        )
    csv.field_size_limit(max(TEXT_LIMIT, len(text)))
    delimiter = "\t" if suffix == ".tsv" else ","
    if delimiter == ",":
        try:
            delimiter = csv.Sniffer().sniff(text[:8192], delimiters=",;").delimiter
        except csv.Error:
            pass
    return notice + table(
        csv.reader(io.StringIO(text, newline=""), delimiter=delimiter),
        header=True,
        limit=100,
        columns=30,
        cell_length=2000,
    )


def render(kind: str, name: str, data: bytes) -> str:
    suffix = Path(name).suffix.lower()
    if kind == "html":
        return passive(data.decode("utf-8-sig"))
    if kind in {"table", "markdown", "mermaid", "text"}:
        return render_text(
            kind,
            name,
            data[:TEXT_LIMIT].decode("utf-8-sig", errors="replace"),
            len(data) > TEXT_LIMIT,
        )
    if kind == "notebook":
        return notebook(data)
    if kind == "document":
        return document(data, suffix)
    if kind == "archive":
        from ._file_inspector import archive_view

        return archive_view(data, name, None)
    if kind == "sqlite":
        from ._file_inspector import database_view

        return database_view(data, None)
    if kind == "font":
        if len(data) > 10 << 20:
            raise ValueError("Font preview is limited to 10 MiB.")
        src = base64.b64encode(data).decode("ascii")
        specimen = "The quick brown fox jumps over the lazy dog."
        sizes = "".join(
            f'<p style="font-size:{size}px"><small>{size} px</small><br>{specimen}</p>'
            for size in (12, 16, 24, 40, 64)
        )
        return f'<style>@font-face{{font-family:specimen;src:url("data:font/{suffix[1:]};base64,{src}")}}.specimen{{font-family:specimen}}small{{font:12px ui-monospace,monospace}}</style><section class="specimen"><p style="font-size:24px">ABCDEFGHIJKLMNOPQRSTUVWXYZ<br>abcdefghijklmnopqrstuvwxyz<br>0123456789 !?&amp;@#%(){{}}[]</p>{sizes}</section>'
    if kind == "svg":
        src = base64.b64encode(data).decode("ascii")
        return f'<img alt="{escape(name)}" src="data:image/svg+xml;base64,{src}">'
    raise ValueError("Unsupported file format.")


def header(name: str, inspector: bool = False) -> str:
    policy = (
        "default-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src data:; base-uri 'none'; form-action "
        + ("skid-preview:" if inspector else "'none'")
    )
    return f'<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="{policy}"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{escape(name)}</title><style>{CSS}</style></head><body>'


def main() -> None:
    if sys.argv[1] == "markdown-images":
        text = sys.stdin.buffer.read((64 << 20) + 1)
        if len(text) > 64 << 20 or text.count(b"\n") >= 1_200_000:
            print('{"images":[],"end":""}')
            return
        resources: list[dict[str, str]] = []
        page = PassiveHTML(resources)
        page.parts.append(header(sys.argv[2]))
        if sys.argv[3:4] == ["partial"]:
            page.parts.append(source_notice(int(sys.argv[4])))
        page.feed(
            MarkdownIt("commonmark", {"html": False})
            .enable("table")
            .render(text.decode("utf-8-sig"))
        )
        page.close()
        print(
            json.dumps(
                {"images": resources, "end": "".join(page.parts) + "</body></html>"},
                ensure_ascii=False,
            )
        )
        return
    if sys.argv[1] == "--inspect":
        from ._file_inspector import inspect, link

        _, kind, name, path, query = sys.argv[1:]
        try:
            body = inspect(kind, name, Path(path), query)
        except (ValueError, OSError):
            body = (
                "<nav>"
                + link("Back to start")
                + "</nav><p>This part of the file could not be previewed.</p>"
            )
    elif len(sys.argv) >= 4 and sys.argv[1] in {"table", "markdown"}:
        kind, name, size = sys.argv[1:4]
        if size not in {"complete", "partial"}:
            raise ValueError("Invalid source preview size.")
        body = render_text(
            kind,
            name,
            sys.stdin.buffer.read().decode("utf-8-sig"),
            size == "partial",
            int(sys.argv[4]) if size == "partial" else None,
        )
    else:
        kind, name = sys.argv[1:]
        data = sys.stdin.buffer.read(ARCHIVE_LIMIT + 1)
        if len(data) > ARCHIVE_LIMIT:
            raise ValueError("File exceeds the preview limit.")
        body = render(kind, name, data)
    sys.stdout.write(header(name, inspector=sys.argv[1] == "--inspect") + body + "</body></html>")


if __name__ == "__main__":
    main()
