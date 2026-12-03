"""Read a selected part of one client-local, verified working-file snapshot."""

from __future__ import annotations

import base64
import codecs
import csv
import gzip
import io
import posixpath
import sqlite3
import struct
import tarfile
import time
import zipfile
from contextlib import ExitStack
from datetime import UTC, datetime
from html import escape
from itertools import islice
from pathlib import Path
from urllib.parse import parse_qsl, urlencode

from markdown_it import MarkdownIt

from ._file_preview import ARCHIVE_LIMIT, ENTRY_LIMIT, TEXT_LIMIT, passive, table

LARGE_TEXT_LIMIT = 256 << 20
LOCAL = "skid-preview://file/"


def link(label: str, **selection: str | int) -> str:
    url = escape(LOCAL + "?" + urlencode(selection), quote=True)
    return f'<a href="{url}">{escape(label)}</a>'


def page_navigation(page: int, more: bool, *, total: int | None = None, **selection: str) -> str:
    if page == 1 and not more:
        return ""
    items = []
    if page > 1:
        items.append(link("Previous", page=page - 1, **selection))
    items.append(f"Page {page:,}" if total is None else f"Page {page:,} of {total:,}")
    if more:
        items.append(link("Next", page=page + 1, **selection))
    hidden = "".join(
        f'<input type="hidden" name="{escape(k)}" value="{escape(v, quote=True)}">'
        for k, v in selection.items()
    )
    maximum = f' max="{total}"' if total is not None else ""
    items.append(
        f'<form method="get" action="{LOCAL}">{hidden}<label>Go to page '
        f'<input type="number" name="page" min="1"{maximum} value="{page}" required></label> '
        '<button type="submit">Go</button></form>'
    )
    return "<nav>" + "".join(f"<span>{item}</span>" for item in items) + "</nav>"


def archive_view(data: bytes, name: str, selection: dict[str, str] | None) -> str:
    # The imported document owns all member bytes. No member name becomes a filesystem path.
    with ExitStack() as stack:
        members = []
        if zipfile.is_zipfile(io.BytesIO(data)):
            eocd = data.rfind(b"PK\x05\x06", max(0, len(data) - 65557))
            if eocd < 0 or struct.unpack_from("<H", data, eocd + 10)[0] > 2048:
                raise ValueError("Archive contains more than 2,048 entries.")
            z = stack.enter_context(zipfile.ZipFile(io.BytesIO(data)))
            infos = z.infolist()
            if len(infos) > 2048 or sum(item.file_size for item in infos) > min(
                ARCHIVE_LIMIT, len(data) * 200
            ):
                raise ValueError("Archive exceeds its preview limits.")
            for item in infos:
                when = datetime(*item.date_time).strftime("%Y-%m-%d %H:%M")
                members.append((item.filename, item.file_size, item.is_dir(), when, item))

            def read(member):
                with z.open(member) as stream:
                    return stream.read(ENTRY_LIMIT + 1)
        else:
            if data.startswith(b"\x1f\x8b"):
                limit = min(ARCHIVE_LIMIT, len(data) * 200)
                with gzip.GzipFile(fileobj=io.BytesIO(data)) as stream:
                    plain = stream.read(limit + 1)
                if len(plain) > limit:
                    raise ValueError("Expanded archive exceeds its preview limits.")
                data = plain
            if name.lower().endswith(".gz") and not name.lower().endswith(".tar.gz"):
                members.append((name[:-3] or "contents", len(data), False, "", None))

                def read(member):
                    return data[: ENTRY_LIMIT + 1]
            else:
                tar = stack.enter_context(tarfile.open(fileobj=io.BytesIO(data), mode="r:"))
                prior = {}
                for item in tar:
                    if len(members) >= 2048:
                        raise ValueError("Archive contains more than 2,048 entries.")
                    content = prior.get(item.linkname) if item.islnk() else item
                    if content is None or not (content.isfile() or content.isdir()):
                        continue
                    prior[item.name] = content
                    when = datetime.fromtimestamp(item.mtime, UTC).strftime("%Y-%m-%d %H:%M UTC")
                    members.append((item.name, content.size, content.isdir(), when, content))

                def read(member):
                    stream = tar.extractfile(member)
                    if stream is None:
                        raise ValueError("Archive entry is unavailable.")
                    with stream:
                        return stream.read(ENTRY_LIMIT + 1)

        if selection is None:
            return table(
                [
                    ("Entry", "Bytes", "Modified"),
                    *((n, f"{size:,}", when) for n, size, _, when, _ in members),
                ],
                header=True,
            )
        folder = selection.get("folder", "")
        nav = link("Parent folder", folder=posixpath.dirname(folder.rstrip("/"))) if folder else ""
        if "entry" in selection:
            index = int(selection["entry"])
            if not 0 <= index < len(members):
                raise ValueError("Archive entry is unavailable.")
            path, size, directory, _, member = members[index]
            nav = (
                "<nav>"
                + link("Back to archive", folder=folder)
                + "</nav><h2>"
                + escape(path)
                + "</h2>"
            )
            if directory or size > ENTRY_LIMIT:
                return nav + "<p>This entry exceeds the 10 MiB preview limit.</p>"
            content = read(member)
            if len(content) != size:
                raise ValueError("Archive entry is incomplete.")
            image_types = {
                ".png": "image/png",
                ".jpg": "image/jpeg",
                ".jpeg": "image/jpeg",
                ".gif": "image/gif",
                ".bmp": "image/bmp",
                ".webp": "image/webp",
                ".ico": "image/x-icon",
                ".avif": "image/avif",
                ".svg": "image/svg+xml",
            }
            if mime := image_types.get(Path(path).suffix.lower()):
                encoded = base64.b64encode(content).decode("ascii")
                return (
                    nav
                    + f'<img alt="{escape(path, quote=True)}" src="data:{mime};base64,{encoded}">'
                )
            try:
                if b"\0" in content[:TEXT_LIMIT]:
                    raise UnicodeError()
                # An incomplete trailing codepoint is outside the first MiB.

                text = codecs.getincrementaldecoder("utf-8-sig")().decode(
                    content[:TEXT_LIMIT], final=size <= TEXT_LIMIT
                )
            except UnicodeError:
                return nav + "<p>Only UTF-8 text and images can be opened inside an archive.</p>"
            limited = "<small>Showing the first MiB.</small>" if size > TEXT_LIMIT else ""
            return nav + limited + "<pre>" + escape(text) + "</pre>"
        prefix = folder.rstrip("/") + "/" if folder else ""
        folders = set()
        files = []
        for index, (original, size, directory, modified, _) in enumerate(members):
            normal = "/".join(bit for bit in original.split("/") if bit)
            if not normal.startswith(prefix):
                continue
            rest = normal[len(prefix) :]
            if not rest:
                continue
            leaf, slash, _ = rest.partition("/")
            if slash or directory:
                folders.add(leaf)
            else:
                files.append((leaf, index, size, modified))
        rows = ['<div class="scroll"><table><tr><th>Name</th><th>Bytes</th><th>Modified</th></tr>']
        for leaf in sorted(folders):
            rows.append(
                "<tr><td>" + link(leaf + "/", folder=prefix + leaf) + "</td><td></td><td></td></tr>"
            )
        for leaf, index, size, modified in sorted(files):
            rows.append(
                "<tr><td>"
                + link(leaf, folder=folder, entry=index)
                + f"</td><td>{size:,}</td><td>{escape(modified)}</td></tr>"
            )
        rows.append("</table></div>")
        return f"<nav>{nav}<strong>{escape(folder or 'Archive contents')}</strong></nav>" + "".join(
            rows
        )


def database_view(data: bytes, selection: dict[str, str] | None) -> str:
    if not data.startswith(b"SQLite format 3\0"):
        raise ValueError("The file is not a SQLite database.")
    db = sqlite3.connect(":memory:")
    try:
        db.deserialize(data)
        db.execute("PRAGMA trusted_schema=OFF")
        db.execute("PRAGMA query_only=ON")
        deadline = time.monotonic() + 5
        db.set_progress_handler(lambda: int(time.monotonic() > deadline), 2000)
        names: list[str] = [
            str(r[0])
            for r in db.execute(
                "SELECT name FROM pragma_table_list WHERE schema='main' AND type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name LIMIT 101"
            )
        ]
        if len(names) > 100:
            raise ValueError("Database contains more than 100 tables.")
        if not names:
            return "<p>No tables.</p>"
        chosen = names if selection is None else [selection.get("table", names[0])]
        page = int((selection or {}).get("page", 1))
        if page < 1 or page > 2**31 or chosen[0] not in names:
            raise ValueError("Table page is unavailable.")

        def quote(identifier: str) -> str:
            return '"' + identifier.replace('"', '""') + '"'

        parts = []
        if selection is not None and len(names) > 1:
            tabs = [
                f'<strong aria-current="page">{escape(n)}</strong>'
                if n == chosen[0]
                else link(n, table=n)
                for n in names
            ]
            parts.append("<nav>Tables " + " · ".join(tabs) + "</nav>")
        for name in chosen:
            target = quote(name)
            count = db.execute(f"SELECT count(*) FROM {target}").fetchone()[0]
            columns = [r[1] for r in db.execute(f"PRAGMA table_xinfo({target})") if r[6] != 1][:50]
            if not columns:
                continue
            fields = ", ".join(
                f"CASE WHEN typeof({c})='blob' THEN '[blob: ' || length({c}) || ' bytes]' ELSE substr(CAST({c} AS TEXT),1,1024) END"
                for c in map(quote, columns)
            )
            offset = (page - 1) * 50
            if offset and offset >= count:
                raise ValueError("Table page is unavailable.")
            rows = db.execute(f"SELECT {fields} FROM {target} LIMIT 50 OFFSET ?", (offset,))
            parts.append(f"<h2>{escape(name)}</h2><p>{count:,} rows · {len(columns):,} columns</p>")
            if selection is not None:
                parts.append(
                    page_navigation(page, offset + 50 < count, total=(count + 49) // 50, table=name)
                )
            parts.append(
                table(
                    [columns, *([v if v is not None else "NULL" for v in r] for r in rows)],
                    header=True,
                )
            )
        return "".join(parts)
    finally:
        db.close()


def inspect(kind: str, name: str, path: Path, query: str) -> str:
    selection = dict(parse_qsl(query, max_num_fields=4, keep_blank_values=True))
    length = path.stat().st_size
    if kind in {"archive", "sqlite"}:
        if length > ARCHIVE_LIMIT:
            raise ValueError("File exceeds the 50 MiB preview limit.")
        data = path.read_bytes()
        return (
            archive_view(data, name, selection)
            if kind == "archive"
            else database_view(data, selection)
        )
    if kind not in {"text", "markdown", "table"} or length > LARGE_TEXT_LIMIT:
        raise ValueError("File exceeds the 256 MiB text preview limit.")
    page = int(selection.get("page", 1))
    if not 1 <= page <= (5_000_000 + 31) // 32:
        raise ValueError("Text page is unavailable.")
    with path.open(encoding="utf-8-sig", newline="") as source:
        if kind == "markdown" and selection.get("view") != "source" and length <= 64 << 20:
            text = source.read()
            if text.count("\n") < 1_200_000:
                return (
                    "<nav>"
                    + link("Show source", view="source")
                    + "</nav>"
                    + passive(
                        MarkdownIt("commonmark", {"html": False}).enable("table").render(text)
                    )
                )
            source.seek(0)
        is_table = kind == "table" and selection.get("view") != "source"
        nav = ""
        if kind == "table" or kind == "markdown" and length <= 64 << 20:
            rendered = selection.get("view") != "source"
            nav = (
                "<nav>"
                + (
                    link("Show source", view="source")
                    if rendered
                    else link("Show table" if kind == "table" else "Show rendered markdown")
                )
                + "</nav>"
            )
        start = (page - 1) * 32
        if is_table:
            csv.field_size_limit(LARGE_TEXT_LIMIT)
            delimiter = "\t" if name.lower().endswith(".tsv") else ","
            if delimiter == ",":
                try:
                    delimiter = csv.Sniffer().sniff(source.read(8192), delimiters=",;").delimiter
                except csv.Error:
                    pass
                source.seek(0)
            records = list(islice(csv.reader(source, delimiter=delimiter), start, start + 33))
            shown = len(records)
            content = table(records[:32], header=page == 1, columns=1024, cell_length=TEXT_LIMIT)
        else:
            lines = list(islice(source, start, start + 33))
            shown = len(lines)
            content = "<pre>" + escape("".join(lines[:32])) + "</pre>"
        if not shown and start:
            raise ValueError("Text page is unavailable.")
        return nav + page_navigation(page, shown > 32, view=selection.get("view", "")) + content
