"""Translate one Claude control request, without changing its native choices."""

from __future__ import annotations

import json
from typing import TYPE_CHECKING, Any
from urllib.parse import urlsplit

from ._claude_history import proposed_plan
from ._input_attachments import file_lines
from ._requests import (
    LINE_LIMIT,
    REVIEW_TEXT_LIMIT,
    Approval,
    Choice,
    ChoiceAnswer,
    ChoiceField,
    CommandOperation,
    Display,
    Field,
    FieldsAnswer,
    FileChange,
    FilesOperation,
    MCPToolOperation,
    Option,
    OptionAnswer,
    PlanOperation,
    Question,
    RawJSON,
    ToolOperation,
    single_line,
)

if TYPE_CHECKING:
    from ._requests import Answered, Operation, OptionKind


def _details(value: str) -> str:
    data = value.replace("\0", "\\0").encode(errors="replace")
    if len(data) <= REVIEW_TEXT_LIMIT:
        return data.decode()
    prefix = data[:REVIEW_TEXT_LIMIT - 48].decode(errors="ignore")
    return f"{prefix}\n… {len(data) - len(prefix.encode())} bytes omitted"


def _line(value: str, *, path: bool = False) -> str:
    text = single_line(value)
    data = text.encode(errors="replace")
    if len(data) <= LINE_LIMIT:
        return text
    if path:
        tail = data[-(LINE_LIMIT - 48):].decode(errors="ignore")
        return f"… {len(data) - len(tail.encode())} bytes · {tail}"
    prefix = data[:LINE_LIMIT - 48].decode(errors="ignore")
    return f"{prefix} … {len(data) - len(prefix.encode())} bytes in details"


def approval(
    native: dict[str, Any], cwd: str, context: str, *, project_init: bool, user_settings: str,
) -> tuple[Display, Approval, dict[str, dict[str, Any]]]:
    name, inputs = native["tool_name"], native["input"]
    suggestions = native.get("permission_suggestions") or []
    details = _details(json.dumps({"input": inputs, "suggestions": suggestions}, ensure_ascii=False, indent=2))
    reason = native.get("decision_reason")
    if not isinstance(reason, str):
        reason = ""
    operation: Operation
    if name == "Bash" and (command := inputs.get("command")) and isinstance(command, str):
        operation = CommandOperation(command, cwd, reason)
        command_line = single_line(f"run {command}")
        summary = command_line if len(command_line.encode(errors="replace")) <= LINE_LIMIT else "run command"
        context_details = {"input": {key: value for key, value in inputs.items() if key != "command"}, "suggestions": suggestions}
        if reason:
            context_details["reason"] = reason
        details = _details(json.dumps(context_details, ensure_ascii=False, indent=2))
    elif name in ("Edit", "NotebookEdit") and (
        isinstance(path := inputs.get("notebook_path" if name == "NotebookEdit" else "file_path"), str) and path
    ):
        patch = ""
        old, new = inputs.get("old_string"), inputs.get("new_string")
        if isinstance(old, str) and isinstance(new, str):
            patch = "\n".join([*("-" + line for line in old.splitlines()), *("+" + line for line in new.splitlines())])
        operation = FilesOperation((FileChange(
            path, change="edit", added=len(new.splitlines()) if isinstance(new, str) else 0,
            removed=len(old.splitlines()) if isinstance(old, str) else 0, diff=_details(patch),
        ),), reason)
        summary = "edit " + _line(path, path=True) if len(path.encode(errors="replace")) <= LINE_LIMIT - 5 else _line("edit " + path, path=True)
    elif name == "ExitPlanMode":
        markdown = proposed_plan(inputs) or "Claude did not include plan text in this request."
        operation = PlanOperation(_details(markdown))
        summary = "approve the proposed plan"
        details = _details(markdown + "\n\n" + details)
    else:
        data = json.dumps(inputs, ensure_ascii=False, separators=(",", ":"))
        raw = RawJSON(data) if len(data.encode(errors="replace")) <= REVIEW_TEXT_LIMIT // 2 else None
        size = 0 if raw is not None else len(data.encode(errors="replace"))
        if name.startswith("mcp__") and len(parts := name.split("__", 2)) == 3 and all(parts[1:]):
            operation = MCPToolOperation(parts[1], parts[2], raw, size)
            summary = _line(f"call {parts[2]} on {parts[1]}")
        else:
            operation = ToolOperation(name, raw, size)
            if name in ("Read", "Write", "MultiEdit") and isinstance(path := inputs.get("file_path"), str):
                verb = "edit" if name == "MultiEdit" else name.lower()
                summary = _line(f"{verb} {path}", path=True)
            elif name == "WebFetch" and isinstance(url := inputs.get("url"), str):
                try:
                    host = urlsplit(url).hostname
                except ValueError:
                    host = None
                summary = _line(f"fetch from {host or url}")
            else:
                summary = _line(f"call {name}")
    suppress_rules = any(native.get(key) for key in (
        "suppress_always_allow_rule", "managed_rules_only", "requires_user_interaction",
        "server_policy_ask_only", "plan_floor_ask_only", "matched_ask_rule", "hook_asked",
    ))
    options: list[Option] = []
    updates = {}
    plan = name == "ExitPlanMode"
    if not plan:
        options.append(Option("allow", "allow_once", "allow once", not project_init))
    if not project_init:
        for index, update in enumerate(suggestions, 1):
            if not isinstance(update, dict) or not isinstance(kind := update.get("type"), str):
                continue
            if (plan and kind != "setMode") or (not plan and suppress_rules):
                continue
            ident = f"native-{index}"
            destination = update.get("destination")
            place = {
                "session": "this session",
                "localSettings": "always in this project, just you (.claude/settings.local.json)",
                "projectSettings": "always in this project, shared (.claude/settings.json)",
                "userSettings": f"always, every project ({user_settings})",
            }.get(destination, f"Claude destination {destination!r}" if destination else "scope not specified by Claude")
            option: OptionKind = "allow_once" if plan else "allow_always"
            if kind == "setMode" and isinstance(mode := update.get("mode"), str):
                label = ("approve plan in " if plan else "set mode to ") + mode
            elif kind in ("addRules", "replaceRules", "removeRules") and isinstance(rules := update.get("rules"), list):
                # Claude silently drops whole-tool rules if ruleContent is null rather than absent.
                rules = [{key: value for key, value in rule.items() if key != "ruleContent" or value is not None}
                         for rule in rules]
                update = {**update, "rules": rules}
                reach = " or ".join(f"{rule['toolName']}({rule['ruleContent']})" if "ruleContent" in rule
                                    else f"all {rule['toolName']} calls" for rule in rules)
                action = {"addRules": "add", "replaceRules": "replace", "removeRules": "remove"}[kind]
                label = f"{action} {update.get('behavior', 'permission')} rule for {reach}"
            elif kind in ("addDirectories", "removeDirectories") and isinstance(dirs := update.get("directories"), list):
                label = f"{'allow access to' if kind == 'addDirectories' else 'remove access to'} {', '.join(dirs)}"
            else:
                option = "other"
                label = f"{kind!r} (Claude's words)"
            options.append(Option(ident, option, single_line(f"{label} · {place}"), not plan))
            updates[ident] = update
    options.append(Option("deny", "reject_once", "keep planning" if plan else "deny", True))
    if not project_init and not plan:
        options.append(Option("stop", "stop", "deny and stop the turn", True))
    return Display(summary, _line(context), details=details), Approval(operation, tuple(options)), updates


def question(inputs: dict[str, Any], context: str, attachments: bool) -> tuple[Display, Question]:
    rows = []
    for index, item in enumerate(inputs["questions"], 1):
        rows.append(Field(str(index), _details(item["question"]), True, ChoiceField(
            tuple(Choice(str(number), single_line(option["label"]), _details(option.get("description") or ""))
                  for number, option in enumerate(item["options"], 1)),
            multi=item.get("multiSelect") is True, other=True, secret=False, note=True, attachments=attachments,
        )))
    return (
        Display("answer a question", _line(context), details=_details(json.dumps(inputs, ensure_ascii=False, indent=2))),
        Question(tuple(rows), (Option("skip", "reject_once", "skip", False),)),
    )


def answer_question(inputs: dict[str, Any], answered: Answered) -> dict[str, Any]:
    answer = answered.answer.body
    if isinstance(answer, OptionAnswer):
        return {"behavior": "deny", "message": "question skipped by the owner"}
    assert isinstance(answer, FieldsAnswer)
    answers, annotations = {}, {}
    for index, item in enumerate(inputs["questions"], 1):
        field = str(index)
        value = answer.values[field]
        assert isinstance(value, ChoiceAnswer)
        selections = [item["options"][int(ident) - 1]["label"] for ident in value.chosen]
        if value.other:
            selections.append(value.other)
        text = ", ".join(selections)
        if files := answered.files.get(field):
            text = "\n\n".join(filter(None, (text, file_lines(files))))
        answers[item["question"]] = text
        if value.note:
            annotations[item["question"]] = {"notes": value.note}
    updates = {**inputs, "answers": answers}
    if annotations:
        updates["annotations"] = annotations
    return {"behavior": "allow", "updatedInput": updates}
