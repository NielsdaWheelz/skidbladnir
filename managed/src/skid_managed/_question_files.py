"""Keep the files named in a custom native question answer after its upload expires."""

from __future__ import annotations

import json
import os
import tempfile
from pathlib import Path
from typing import Any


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
            if path.stat().st_size != attachment["length"]:
                raise ValueError("question attachment length changed")
            quoted = json.dumps(str(destination / relative), ensure_ascii=False)
            label = json.dumps(name, ensure_ascii=False)
            line = f"Attached {attachment['kind']} {label}: {quoted}"
            # The gateway verified the original bytes and prepared any readable text
            # before sealing the upload. Each ordinal owns its own file names.
            text_name = name + ".txt" if len(os.fsencode(name)) <= 251 else "extracted.txt"
            try:
                os.link(staged / f"{index}.text", path.with_name(text_name))
            except FileNotFoundError:
                pass
            else:
                sidecar = json.dumps(str((destination / relative).with_name(text_name)), ensure_ascii=False)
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
