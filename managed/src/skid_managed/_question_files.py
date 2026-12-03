"""Keep the files named in a custom native question answer after its upload expires."""

from __future__ import annotations

import hashlib
import json
import os
import subprocess
import sys
import tempfile
import threading
from pathlib import Path
from typing import Any


# The upstream extractor peaks near 270 MiB per document. Multiple answers may arrive together.
_parsers = threading.Semaphore(2)
_extensions = {".docx", ".xlsx", ".pptx", ".odt", ".ods", ".odp", ".rtf", ".epub", ".ipynb"}


def _extract(path: Path) -> bool:
    extension = path.suffix.lower()
    if extension not in _extensions or path.stat().st_size > 16 << 20:
        return False
    libexec = Path(sys.executable).parent.parent / "libexec"
    with _parsers:
        try:
            result = subprocess.run(
                [
                    libexec / "skid-workflow-node", "--max-old-space-size=192",
                    libexec / "skid-document-text.cjs", path, extension,
                ],
                stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                timeout=15, check=False,
            )
        except subprocess.TimeoutExpired:
            return False
    if result.returncode:
        return False
    sidecar = path.with_name(path.name + ".txt")
    # A valid maximum-length original name can make its optional sidecar too long.
    try:
        with sidecar.open("xb") as stream:
            try:
                stream.write(result.stdout)
            except OSError:
                sidecar.unlink()
                raise
    except OSError:
        return False
    return True


def attached_answer(results: Path, socket_name: str, request: dict[str, Any]) -> str:
    parts = request["attachments"]
    if not isinstance(parts, list) or not 1 <= len(parts) <= 100:
        raise ValueError("invalid question attachments")
    action = request["action_id"]
    thread = request["thread"]
    root = results.parent / "review-passages"
    staged = root / "attachments" / socket_name / action
    retained = root / "question-files" / thread
    retained.mkdir(mode=0o700, parents=True, exist_ok=True)
    destination = retained / action
    lines = []
    with tempfile.TemporaryDirectory(dir=retained) as temporary:
        files = Path(temporary) / "files"
        files.mkdir(mode=0o700)
        for index, attachment in enumerate(parts):
            record = json.loads((staged / f"{index}.json").read_bytes())
            manifest = record["manifest"]
            if (
                not record["sealed"]
                or manifest["attachment"] != attachment
                or manifest["target"]["thread"] != thread
                or manifest["epoch"] != request["epoch"]
                or manifest["interactionId"] != request["interaction_id"]
            ):
                raise ValueError("question attachment changed")
            name = attachment["name"]
            if not name or name in (".", "..") or Path(name).name != name:
                raise ValueError("invalid question attachment name")
            relative = Path(str(index)) / name
            path = files / relative
            path.parent.mkdir(mode=0o700)
            os.link(staged / f"{index}.input", path)
            with path.open("rb") as stream:
                if (
                    path.stat().st_size != attachment["length"]
                    or hashlib.file_digest(stream, "sha256").hexdigest() != attachment["sha256"]
                ):
                    raise ValueError("question attachment bytes changed")
            quoted = json.dumps(str(destination / relative), ensure_ascii=False)
            label = json.dumps(name, ensure_ascii=False)
            line = f"Attached {attachment['kind']} {label}: {quoted}"
            if _extract(path):
                sidecar = json.dumps(str(destination / relative) + ".txt", ensure_ascii=False)
                line += f" (text extracted to: {sidecar})"
            lines.append(line)
        index_line = ""
        if len(parts) > 1:
            # Codex may shorten a long tool result before the model sees the middle files.
            index = "attachments.txt"
            (files / index).write_text("\n".join(lines) + "\n", encoding="utf-8")
            index_line = "All attached files: " + json.dumps(str(destination / index), ensure_ascii=False)
        files.rename(destination)
    return "\n\n".join(filter(None, (index_line, request["answer"], "\n".join(lines))))
