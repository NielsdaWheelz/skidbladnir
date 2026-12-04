"""Tool facts over the existing visible projection. Body offsets are UTF-8 bytes."""

from __future__ import annotations

import posixpath
import shlex
import unicodedata

from ._review_items import display_json, visible_text


def _label(value: str) -> str:
    value = "".join(
        repr(char)[1:-1] if unicodedata.category(char) in ("Cc", "Zl", "Zp") else char
        for char in value[:256]
    )
    return value.encode()[:256].decode(errors="ignore")


def _body(step: dict, visible: str, *, prefix: str = "", suffix: str = "") -> None:
    start = len(visible_text(prefix).encode())
    end = len(visible.encode()) - len(visible_text(suffix).encode())
    if start < end:
        step["body"] = {"startByte": start, "endByte": end}


def codex_step(item: dict, visible: str) -> dict | None:
    step = {"id": item["id"]}
    kind = item["type"]
    if kind == "reasoning":
        _body(step, visible)
        return {**step, "verb": "think"}
    match kind:
        case "commandExecution":
            verb, obj = "run", item.get("command", "")
            try:
                argv = shlex.split(obj)
            except ValueError:
                argv = []
            if (
                len(argv) == 3
                and posixpath.basename(argv[0]) in ("sh", "bash", "zsh", "fish", "dash", "ksh")
                and argv[1] in ("-c", "-lc")
            ):
                obj = argv[2]
            match item.get("commandActions"):
                case [{"type": "read", "path": str(path)}]:
                    verb, obj = "read", path
                case [{"type": "search", "query": str(query)}]:
                    verb, obj = "search", query
                case [{"type": "listFiles", "path": str(path)}]:
                    verb, obj = "search", path
            if (exit_code := item.get("exitCode")) is not None:
                step["exit"] = exit_code
            if item.get("aggregatedOutput"):
                head = item.get("command", "")
                if item.get("status") == "declined":
                    head = f"$ {head}\n" + (
                        "Terminal interaction · Declined"
                        if item.get("source") == "unifiedExecInteraction"
                        else "Declined"
                    )
                _body(
                    step,
                    visible,
                    prefix=head + "\n" if head else "",
                    suffix=f"\nexit {exit_code}"
                    if exit_code is not None and item.get("status") != "declined"
                    else "",
                )
        case "fileChange":
            changes = item.get("changes") or []
            paths = list(
                dict.fromkeys((c.get("kind") or {}).get("move_path") or c["path"] for c in changes)
            )
            verb, obj = (
                "edit",
                paths[0] if len(paths) == 1 else f"{len(paths)} files" if paths else "",
            )
            if paths and (len(paths) > 1 or _label(obj) != obj):
                step["paths"] = paths
            if changes and item.get("status") in ("inProgress", "completed"):
                head = (
                    ("Proposed patch\n" if item["status"] == "inProgress" else "")
                    + changes[0]["path"]
                    + "\n"
                )
                if visible.startswith(visible_text(head)):
                    _body(
                        step,
                        visible,
                        prefix=head,
                        suffix="\n" + item["_output"]
                        if item.get("_output") and item["status"] == "completed"
                        else "",
                    )
                    added = removed = 0
                    for change in changes:
                        diff = change["diff"]
                        match change["kind"]["type"]:
                            case "add":
                                added += diff.count("\n") + bool(diff and not diff.endswith("\n"))
                            case "delete":
                                removed += diff.count("\n") + bool(diff and not diff.endswith("\n"))
                            case "update":
                                hunks = False
                                for line in diff.split("\n"):
                                    if line.startswith("@@"):
                                        hunks = True
                                    elif hunks:
                                        added += line.startswith("+")
                                        removed += line.startswith("-")
                    step.update(added=added, removed=removed)
        case "mcpToolCall" | "dynamicToolCall":
            verb = "call"
            obj = f"{item['server']}.{item['tool']}" if kind == "mcpToolCall" else item["tool"]
            _body(step, visible, prefix=obj + "\n" + display_json(item["arguments"]) + "\n")
        case "webSearch":
            verb, obj = "web", item["query"]
            _body(step, visible, prefix=f"web search · {obj}\n")
        case "collabAgentToolCall":
            verb, obj = "ask", item.get("prompt") or item["tool"]
            _body(step, visible, prefix=f"{item['tool']} · {item['status']}\n")
        case "imageView":
            verb, obj = "read", item["path"]
        case "imageGeneration":
            verb, obj = "write", item.get("savedPath") or "image"
        case _:
            return None
    step["verb"] = verb
    if obj:
        step["object"] = _label(obj)
    states = {"inProgress": "running", "completed": "done", "failed": "failed", "declined": "declined"}
    status = item.get("status")
    if isinstance(status, str) and status in states:
        step["state"] = states[status]
    return step


_CLAUDE_TOOLS = {
    "Bash": ("run", "command"),
    "PowerShell": ("run", "command"),
    "Read": ("read", "file_path"),
    "Grep": ("search", "pattern"),
    "Glob": ("search", "pattern"),
    "Edit": ("edit", "file_path"),
    "MultiEdit": ("edit", "file_path"),
    "NotebookEdit": ("edit", "notebook_path"),
    "Write": ("write", "file_path"),
    "WebFetch": ("fetch", "url"),
    "WebSearch": ("web", "query"),
    "Agent": ("ask", "description"),
    "Task": ("ask", "description"),
    "AskUserQuestion": ("ask", ""),
    "EnterPlanMode": ("plan", ""),
    "ExitPlanMode": ("plan", ""),
}


def claude_step(part: dict, ident: str, visible: str) -> dict | None:
    match part["type"]:
        case "tool_use" | "server_tool_use" if call := part.get("id"):
            name = part["name"]
            verb, field = _CLAUDE_TOOLS.get(name, ("call", ""))
            obj = (
                inputs.get(field)
                if field and isinstance(inputs := part.get("input"), dict)
                else None
            )
            label = _label(obj if isinstance(obj, str) and obj else name)
            step = {"id": call, "verb": verb, "object": label}
            if verb in ("edit", "write") and isinstance(obj, str) and obj != label:
                step["paths"] = [obj]
            return step
        case "tool_result" if call := part.get("tool_use_id"):
            failed = part.get("is_error")
            step = {"id": call, "state": "failed" if failed else "done"}
            _body(step, visible, prefix="error\n" if failed else "")
            return step
        case "thinking" | "redacted_thinking":
            step = {"id": ident, "verb": "think"}
            _body(step, visible)
            return step
    return None
