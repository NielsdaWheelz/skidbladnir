"""One scratch folder is one project. Promotion preserves every working path."""

from __future__ import annotations

import fcntl
import json
import socket
from pathlib import Path
from typing import Any
from uuid import UUID

from ._worker_review import replace_file


def registration(results: Path, cwd: Path) -> Path | None:
    if cwd.parent != (results.parent / "scratch").resolve():
        return None
    try:
        if str(UUID(cwd.name)) != cwd.name:
            return None
    except ValueError:
        return None
    return results / "projects" / (cwd.name + ".json")


def unfinished(controls: dict[str, Any]) -> bool:
    awaiting = controls.get("awaiting", {})
    return (
        controls["state"] != "idle"
        or bool(awaiting.get("messageQuestions"))
        or any(
            row["kind"] == "queued input"
            or (
                row["kind"] in ("turn", "agent", "child", "subagent", "workflow", "phase", "task")
                and row["state"].lower()
                not in {
                    "idle",
                    "completed",
                    "complete",
                    "done",
                    "failed",
                    "cancelled",
                    "canceled",
                    "interrupted",
                    "rolled_back",
                    "stopped",
                    "shutdown",
                    "closed",
                }
            )
            for row in controls.get("work", ())
        )
    )


def promote(results: Path, cwd: Path, address: Path, title: str, action: str) -> str:
    marker = registration(results, cwd)
    if marker is None:
        raise ValueError("choose a scratch conversation")
    marker.parent.mkdir(mode=0o700, exist_ok=True)
    # Only promotions serialize. No files or provider sessions are moved.
    with (marker.parent / "promotion.lock").open("a+b") as guard:
        fcntl.flock(guard, fcntl.LOCK_EX)
        if marker.exists():
            return cwd.name
        try:
            for path in results.glob("managed-*.identity.json"):
                row = json.loads(path.read_bytes())
                if row["cwd"] != str(cwd):
                    continue
                key = path.name.removeprefix("managed-").removesuffix(".identity.json")
                peer = address.with_name(key)
                if peer == address:
                    continue
                with (results / f"managed-{key}.lock").open("rb") as lease:
                    try:
                        fcntl.flock(lease, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    except BlockingIOError:
                        with socket.socket(socket.AF_UNIX) as client:
                            client.settimeout(2)
                            client.connect(str(peer))
                            client.sendall(b'{"op":"review-controls"}\n')
                            with client.makefile("rb") as reader:
                                controls = json.loads(reader.readline(1048576))
                        busy = unfinished(controls)
                    else:
                        saved = json.loads((results / f"managed-{key}.json").read_bytes())
                        busy = any(
                            entry.get("input_mode") and entry["state"] == "queued"
                            for entry in saved["entries"].values()
                        )
                if busy:
                    raise ValueError(f"finish or inspect pending work in {row['thread']}")
        except (OSError, KeyError, json.JSONDecodeError) as error:
            raise ValueError("could not verify the other conversations in this folder") from error
        replace_file(
            marker, json.dumps({"cwd": str(cwd), "title": title, "action": action}).encode()
        )
    return cwd.name
