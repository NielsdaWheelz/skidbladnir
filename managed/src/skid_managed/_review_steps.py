"""Tool facts over the existing visible projection. Body offsets are UTF-8 bytes."""

from __future__ import annotations

import posixpath
import shlex
import unicodedata
from datetime import UTC, datetime
from typing import Any, Literal

from ._review_items import block, display_json, review_timestamp, visible_text

type RowRole = Literal["prompt", "reply", "step"]
type Actor = Literal["owner", "author", "agent", "child", "harness"]
type State = Literal["running", "done", "failed", "declined", "stopped", "unknown"]
type Verb = Literal[
    "think", "plan", "read", "search", "run", "edit", "write", "web", "fetch", "call", "ask",
    "see", "allow", "deny", "answer", "sys", "other",
]


class ProviderRecord(dict[str, Any]):
    """Wire bytes kept off the public mapping through projection and persistence."""

    def __init__(self, value: dict[str, Any], raw: bytes) -> None:
        super().__init__(value)
        self.raw = raw


def typed_row(
    row: dict[str, Any], role: RowRole, step: dict[str, Any], *, actor: Actor,
    timestamp: object = None, observed: bool = False, display_only: bool = False,
) -> dict[str, Any]:
    row["role"] = role
    step.setdefault("id", row["id"])
    step.setdefault("state", "done")
    step["actor"] = {"kind": actor}
    if stamp := review_timestamp(timestamp):
        step["at"] = {"value": stamp, "source": "provider"}
    elif observed:
        step["at"] = {"value": datetime.now(UTC).isoformat(), "source": "observed"}
    row["step"] = step
    if display_only:
        row["source"]["displayOnly"] = True
    return row


def activity(
    provider: str, thread: str, turn: str, item: str, kind: str, verb: Verb, obj: str,
    *, text: str = "", state: State = "done", timestamp: object = None, observed: bool = False,
    app_only: bool = False,
) -> dict[str, Any]:
    row = block(provider, thread, turn, item, kind, None, text or obj)
    if app_only:
        row["source"]["appOnly"] = True
    step = {"verb": verb, "object": _label(obj), "state": state}
    if text:
        _body(step, row["visibleText"])
    return typed_row(
        row, "step", step, actor="harness" if verb == "sys" else "agent",
        timestamp=timestamp, observed=observed, display_only=True,
    )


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


def codex_step(item: dict, visible: str, *, state: State = "done") -> dict:
    step = {"id": item["id"], "state": state}
    kind = item["type"]
    match kind:
        case "userMessage" | "agentMessage":
            return step
        case "reasoning" | "plan":
            verb = "think" if kind == "reasoning" else "plan"
            obj = visible.partition("\n")[0] or ("reasoning" if kind == "reasoning" else "plan")
            _body(step, visible)
        case "commandExecution":
            verb, obj = "run", item.get("command", "")
            if isinstance(cwd := item.get("cwd"), str):
                step["directory"] = _label(cwd)
            command = visible_text(obj)
            start = 2 if item.get("status") == "declined" else 0
            if command and visible.startswith(("$ " if start else "") + command):
                step["input"] = {"startByte": start, "endByte": start + len(command.encode())}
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
                if "body" in step:
                    step["output"] = step["body"]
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
                    if "body" in step:
                        step["diff"] = step["body"]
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
            name = f"{item['server']}.{item['tool']}" if kind == "mcpToolCall" else item["tool"]
            args = display_json(item["arguments"])
            obj = name + (" " + args if args not in ("{}", "null") else "")
            if visible.startswith(visible_text(name + "\n" + args)):
                start = len(visible_text(name + "\n").encode())
                step["input"] = {
                    "startByte": start,
                    "endByte": start + len(visible_text(args).encode()),
                }
            _body(step, visible, prefix=name + "\n" + args + "\n")
            if "body" in step:
                step["output"] = step["body"]
        case "webSearch":
            verb, obj = "web", item["query"]
            _body(step, visible, prefix=f"web search · {obj}\n")
            if isinstance(results := item.get("results"), list):
                step["count"] = {"value": len(results), "unit": "results"}
        case "collabAgentToolCall":
            verb, obj = "ask", item.get("prompt") or item["tool"]
            _body(step, visible, prefix=f"{item['tool']} · {item['status']}\n")
            if len(children := item["receiverThreadIds"]) == 1:
                step["child"] = children[0]
        case "subAgentActivity":
            verb, obj = "ask", f"{item['agentPath']} · {item['kind']}"
            step["child"] = item["agentThreadId"]
        case "imageView":
            verb, obj = "see", item["path"]
        case "imageGeneration":
            verb, obj = "see", item.get("savedPath") or "image generation"
        case "functionCallOutput":
            verb, obj = "call", item.get("name") or "tool result"
            _body(step, visible)
            if "body" in step:
                step["output"] = step["body"]
        case (
            "hookPrompt" | "sleep" | "enteredReviewMode" | "exitedReviewMode" | "contextCompaction"
        ):
            verb = "sys"
            obj = "hook supplied context" if kind == "hookPrompt" else visible.partition("\n")[0]
            _body(step, visible)
        case _:
            verb, obj = "other", kind
            _body(step, visible)
    step["verb"] = verb
    if obj:
        step["object"] = _label(obj)
    states = {
        "inProgress": "running",
        "completed": "done",
        "failed": "failed",
        "declined": "declined",
        "interrupted": "stopped",
        "cancelled": "stopped",
    }
    status = item.get("status")
    if isinstance(status, str):
        step["state"] = states.get(status, "unknown")
        if step["state"] == "running" and state != "running":
            step["state"] = state if state in {"failed", "stopped"} else "unknown"
    if step["state"] == "done" and step.get("exit", 0) != 0:
        step["state"] = "failed"
    if type(duration := item.get("durationMs")) is int and duration >= 0:
        step["took"] = {"millis": duration, "source": "provider"}
    return step


# These are not conversation records. In particular, realtime media and SDP
# are transport payloads, not text the ledger can faithfully present.
CODEX_EXCLUSIONS = {
    "thread/realtime/outputAudio/delta": "realtime media transport",
    "thread/realtime/sdp": "realtime connection negotiation",
    "account/chatgptAuthTokens/refresh": "credential callback",
    "attestation/generate": "credential attestation callback",
    "account/gatewayOAuth/changed": "account login protocol and authorization URL",
    "account/login/completed": "account login protocol",
    "mcpServer/oauthLogin/completed": "tool-server login protocol",
    "account/updated": "account state, not conversation state",
    "account/rateLimits/updated": "account state, not conversation state",
    "app/list/updated": "app inventory, not conversation state",
    "skills/changed": "installation inventory, not conversation state",
    "project/changed": "workspace inventory, not conversation state",
    "remoteControl/status/changed": "host connection state, not conversation state",
    "externalAgentConfig/import/progress": "installation operation, not conversation state",
    "externalAgentConfig/import/completed": "installation operation, not conversation state",
    "fs/changed": "unbound filesystem watch",
    "thread/search/partial": "unbound application search request",
    "fuzzyFileSearch/sessionUpdated": "unbound application search request",
    "fuzzyFileSearch/sessionCompleted": "unbound application search request",
    "command/exec/outputDelta": "unbound execution process",
    "process/outputDelta": "unbound execution process",
    "process/exited": "unbound execution process",
    "mcpServer/event/stream/notification": "unbound tool-server subscription",
    "mcpServer/startupStatus/updated (unscoped)": "unbound tool-server startup",
    "windows/worldWritableWarning": "host setup diagnostic",
    "windowsSandbox/setupCompleted": "host setup diagnostic",
    "applyPatchApproval": "legacy callback without the managed thread address",
    "execCommandApproval": "legacy callback without the managed thread address",
    "mcpServer/elicitation/request (app RPC)": "unavailable to the conversation by embedded app request scope",
    "serverRequest/resolved (unowned)": "settlement of an already-completed or unrelated callback",
}

_CODEX_SYSTEM_EVENTS = {
    "thread/started": "conversation opened",
    "thread/status/changed": "conversation status changed",
    "thread/readState/changed": "conversation read state changed",
    "thread/archived": "conversation archived",
    "thread/deleted": "conversation deleted",
    "thread/unarchived": "conversation unarchived",
    "thread/closed": "conversation closed",
    "thread/reverted": "conversation rewound",
    "thread/name/updated": "conversation renamed",
    "thread/section/changed": "conversation section changed",
    "thread/attachment/updated": "conversation attachment changed",
    "thread/prediction/updated": "prediction updated",
    "thread/queue/changed": "queue changed",
    "thread/project/updated": "project changed",
    "thread/environment/connected": "environment connected",
    "thread/environment/disconnected": "environment disconnected",
    "thread/settings/updated": "conversation settings changed",
    "serverRequest/resolved": "request closed",
    "mcpServer/startupStatus/updated": "tool server startup changed",
    "model/verification": "model verification",
    "turn/moderationMetadata": "turn moderation",
    "model/safetyBuffering/updated": "model buffering changed",
    "thread/realtime/started": "realtime started",
    "thread/realtime/itemAdded": "realtime item added",
    "thread/realtime/item/started": "realtime item started",
    "thread/realtime/item/completed": "realtime item completed",
    "thread/realtime/closed": "realtime closed",
}


def codex_event(
    method: str, params: dict, *, live_turn: bool = False, root: bool = True,
    terminal_note: str | None = None,
) -> tuple[str, str, dict, bool]:
    """Return the provider identity, projected text and typed facts for a scoped event."""
    ident, verb, state, text = "", "sys", "done", ""
    facts = {}
    export_only = False
    match method:
        case "turn/plan/updated":
            verb = "plan"
            plan = params["plan"]
            current = next(
                (part["step"] for part in plan if part["status"] == "inProgress"), "plan updated"
            )
            facts["plan"] = {
                "current": sum(p["status"] == "completed" for p in plan),
                "total": len(plan),
            }
            explanation = params.get("explanation")
            text = "\n".join([*([explanation] if isinstance(explanation, str) and explanation else []), *(f"{p['status']} · {p['step']}" for p in plan)])
            facts["object"] = _label(current)
            export_only = live_turn
        case "thread/tokenUsage/updated":
            usage = params["tokenUsage"]["last"]
            text = f"tokens · {usage['inputTokens']} in · {usage['outputTokens']} out"
            export_only = live_turn
        case "turn/diff/updated" | "item/fileChange/patchUpdated":
            text = "turn diff updated"
            if method == "turn/diff/updated":
                facts["object"] = text
                text = visible_text(params["diff"])
                if text:
                    facts["diff"] = {"startByte": 0, "endByte": len(text.encode())}
                export_only = live_turn
        case "error" | "thread/realtime/error":
            state = "failed"
            error = params.get("error") or params
            export_only = method == "error" and live_turn
            text = str(error["message"] if export_only else error.get("message") or "provider error")
        case "warning" | "guardianWarning" | "deprecationNotice" | "configWarning":
            from ._codex_diagnostics import warning_text

            public = warning_text(method, params)
            export_only = bool(public) and not (
                method == "guardianWarning" and params["message"].startswith("Automatic approval review approved (")
            )
            text = public or "provider warning"
        case "hook/started" | "hook/completed":
            run = params["run"]
            ident = f"hook/{run['id']}/{run['startedAt']}"
            state = {
                "running": "running",
                "completed": "done",
                "blocked": "declined",
                "stopped": "stopped",
                "failed": "failed",
            }.get(run["status"], "unknown")
            label = visible_text(run.get("statusMessage") or run["eventName"])
            entries = [e["text"] for e in run["entries"] if e["kind"] in ("warning", "stop", "feedback", "error")]
            text = "\n".join([f"hook {run['status']} · {label}", *entries])
            export_only = method == "hook/completed" and (run["status"] != "completed" or bool(entries))
            if type(ms := run.get("durationMs")) is int and ms >= 0:
                facts["took"] = {"millis": ms, "source": "provider"}
            if at := review_timestamp(run["startedAt"]):
                facts["at"] = {"value": at, "source": "provider"}
        case "item/autoApprovalReview/started" | "item/autoApprovalReview/completed":
            ident = "automatic-review/" + params["reviewId"]
            status = params["review"]["status"]
            state = {
                "inProgress": "running",
                "approved": "done",
                "denied": "declined",
                "aborted": "stopped",
                "timedOut": "failed",
            }.get(status, "unknown")
            if status in ("approved", "denied"):
                verb = "allow" if status == "approved" else "deny"
            text = f"automatic approval review · {status}"
            if live_turn and status in ("denied", "timedOut"):
                subject = codex_review_subject(params["action"]) or "tool action"
                text = f"automatic approval review {'denied' if status == 'denied' else 'timed out'} · {subject}"
                export_only = True
            first, last = params["startedAtMs"], params.get("completedAtMs")
            if (at := review_timestamp(first, milliseconds=True)) is not None:
                facts["at"] = {"value": at, "source": "provider"}
            if type(last) is int and last >= first:
                facts["took"] = {"millis": last - first, "source": "provider"}
        case "autoApprovalReview/strictReviewRequired":
            text = "additional safety checks may delay this tool call"
            export_only = live_turn
        case "item/commandExecution/terminalInteraction":
            text = "background terminal interaction"
            if params["stdin"]:
                facts["object"] = text
                text = f"background terminal {params['processId']}\n{params['stdin']}"
                export_only = live_turn
        case "model/rerouted":
            text = f"model rerouted · {params['fromModel']} → {params['toModel']}"
        case "modelProvider/authRecoveryStarted" | "modelProvider/authRecoveryCompleted":
            text = params["message"]
            export_only = True
        case "thread/goal/updated":
            goal = params["goal"]
            text = f"goal {goal['status']} · {goal['objective']}"
            export_only = root
        case "thread/goal/cleared":
            text = "goal cleared"
            export_only = root
        case "thread/compacted":
            text = "conversation compacted"
        case "turn/started" | "turn/completed":
            text = (
                "turn started" if method == "turn/started" else f"turn {params['turn']['status']}"
            )
            if method == "turn/completed":
                turn = params["turn"]
                state = {"completed": "done", "failed": "failed", "interrupted": "stopped"}.get(
                    turn["status"], "unknown"
                )
                if type(ms := turn.get("durationMs")) is int and ms >= 0:
                    facts["took"] = {"millis": ms, "source": "provider"}
                if error := turn.get("error"):
                    if message := error.get("message"):
                        text += "\n" + message
                if terminal_note is not None:
                    facts["object"] = text.partition("\n")[0]
                    text = terminal_note
                    export_only = True
        case "item/reasoning/textDelta" | "item/reasoning/summaryTextDelta":
            verb, text = "think", "streamed reasoning\n" + params["delta"]
        case "item/reasoning/summaryPartAdded":
            verb, text = "think", "reasoning summary part"
        case "item/agentMessage/delta":
            text = "streamed reply text\n" + params["delta"]
        case "item/plan/delta":
            verb, text = "plan", "streamed plan\n" + params["delta"]
        case "item/commandExecution/outputDelta":
            verb, text = "run", "streamed command output\n" + params["delta"]
        case "item/fileChange/outputDelta":
            verb, text = "edit", "streamed patch output\n" + params["delta"]
        case "item/mcpToolCall/progress":
            verb, text = "call", "tool progress\n" + params["message"]
        case (
            "thread/realtime/item/transcript/delta"
            | "thread/realtime/transcript/delta"
            | "thread/realtime/transcript/done"
        ):
            text = "realtime transcript\n" + (params.get("text") or params.get("delta") or "")
        case _:
            if method in _CODEX_SYSTEM_EVENTS:
                text = _CODEX_SYSTEM_EVENTS[method]
            else:
                verb, text = "other", method
    text = visible_text(text)
    obj = _label(text.partition("\n")[0] or method)
    return ident, text, {"verb": verb, "object": obj, "state": state, **facts}, export_only


def codex_review_subject(action: dict[str, Any]) -> str | None:
    match action["type"]:
        case "command":
            return action["command"]
        case "execve":
            return shlex.join(action["argv"] or [action["program"]])
        case "writeStdin":
            return f"write to terminal {action['processId']}"
        case "applyPatch":
            return "edit " + ", ".join(action["files"])
        case "networkAccess":
            return str(action["target"])
        case "mcpToolCall":
            return f"{action['server']}.{action['toolName']}"
        case "requestPermissions":
            return action.get("reason") or "request permissions"
        case _:
            return None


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
    "TodoWrite": ("plan", ""),
    "web_search": ("web", "query"),
    "web_fetch": ("fetch", "url"),
}


def claude_step(part: dict, ident: str, visible: str, *, archived: bool, result: object = None) -> dict:
    kind = part.get("type")
    match kind:
        case "tool_use" | "server_tool_use" if call := part.get("id"):
            name = part.get("name") or "unnamed tool"
            verb, field = _CLAUDE_TOOLS.get(name, ("call", ""))
            obj = (
                inputs.get(field)
                if field and isinstance(inputs := part.get("input"), dict)
                else None
            )
            label = _label(obj if isinstance(obj, str) and obj else name)
            step = {"id": call, "verb": verb, "object": label, "state": "unknown" if archived else "running"}
            if verb in ("edit", "write") and isinstance(obj, str) and obj != label:
                step["paths"] = [obj]
            _body(step, visible, prefix=name + "\n")
            if "body" in step:
                step["input"] = step["body"]
            return step
        case str() if kind == "tool_result" or kind.endswith("_tool_result"):
            failed = part.get("is_error")
            verb = {"web_search_tool_result": "web", "web_fetch_tool_result": "fetch"}.get(kind, "call")
            step = {"id": part.get("tool_use_id") or ident, "verb": verb, "state": "failed" if failed else "done"}
            _body(step, visible, prefix="error\n" if failed else "")
            if "body" in step:
                step["output"] = step["body"]
            if isinstance(result, dict):
                if type(exit_code := result.get("exitCode")) is int:
                    step.update(exit=exit_code, state="failed" if exit_code else step["state"])
                if type(duration := result.get("durationMs")) is int and duration >= 0:
                    step["took"] = {"millis": duration, "source": "provider"}
            return step
        case "thinking" | "redacted_thinking":
            step = {"id": ident, "verb": "think", "object": _label(visible.partition(". ")[0].split("\n")[0])}
            _body(step, visible)
            return step
        case "image" | "document" | "audio":
            return {"verb": "see", "object": _label(part.get("title") or kind)}
        case _:
            step = {"verb": "other", "object": _label(kind if isinstance(kind, str) else "untyped content")}
            _body(step, visible)
            return step
