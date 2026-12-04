"""MCP Apps use the selected Claude session's existing native control connection."""

from __future__ import annotations

import asyncio
import hashlib
import json
import re
from fnmatch import fnmatchcase
from typing import TYPE_CHECKING, Any

from . import _claude_controls
from ._workflow_output import SERVER as WORKFLOW_SERVER

if TYPE_CHECKING:
    from ._worker_claude import ClaudeWorker

REQUIRED = {"mcp_tool_ui_meta_v1", "mcp_read_resource_v1", "mcp_call_result_not_for_model_v1"}


def _name(value: str) -> str:
    return re.sub(r"[^a-zA-Z0-9_-]", "_", value)


def _prefix(server: str) -> str:
    name = _name(server)
    if server.startswith("claude.ai "):
        name = re.sub("_+", "_", name).strip("_")
    return f"mcp__{name}__"


def _ui(tool: dict) -> tuple[str | None, bool]:
    meta = tool.get("_meta", {})
    if not isinstance(meta, dict) or not isinstance(ui := meta.get("ui", {}), dict):
        return None, False
    uri = ui.get("resourceUri") or meta.get("ui/resourceUri")
    visibility = ui.get("visibility")
    return (
        uri if isinstance(uri, str) and uri.startswith("ui://") and len(uri) <= 4096 else None,
        visibility is None or (isinstance(visibility, list) and "app" in visibility),
    )


def _result(raw: dict) -> dict:
    content = raw.get("content")
    result = {k: raw[k] for k in ("structuredContent", "_meta") if k in raw}
    if raw.get("isError") is True:
        result["isError"] = True
    result["content"] = (
        [{"type": "text", "text": content}]
        if isinstance(content, str)
        else content
        if isinstance(content, list)
        else []
    )
    return result


async def _tool(worker: ClaudeWorker, qualified: str) -> tuple[dict, dict, str]:
    if not REQUIRED <= worker.mcp_app_capabilities or not worker.connected:
        raise RuntimeError("This Claude connection does not support MCP Apps")
    _, status = await _claude_controls._request(worker, "mcp_status")
    servers = status.get("mcpServers")
    if not isinstance(servers, list) or not all(
        isinstance(row, dict) and isinstance(row.get("name"), str) for row in servers
    ):
        raise ValueError("Claude returned an incomplete MCP server list")
    matches = []
    for server in servers:
        prefix = _prefix(server["name"])
        if server.get("status") != "connected" or not qualified.startswith(prefix):
            continue
        if any(
            other is not server and (prefix.startswith(p) or p.startswith(prefix))
            for other in servers
            if (p := _prefix(other["name"]))
        ):
            raise PermissionError("Claude MCP server names overlap")
        tools = server.get("tools")
        if not isinstance(tools, list) or not all(
            isinstance(row, dict) and isinstance(row.get("name"), str) for row in tools
        ):
            raise ValueError("Claude did not return the registered MCP tools")
        for tool in tools:
            if prefix + _name(tool["name"]) == qualified:
                matches.append((server, tool))
    if len(matches) != 1:
        raise PermissionError("Claude did not identify one connected MCP tool")
    server, tool = matches[0]
    # Native status coalesces colliding names before returning them. A spelling
    # rewritten by Claude cannot identify the original raw MCP tool for an app.
    if tool["name"] != _name(tool["name"]):
        raise PermissionError("The original MCP tool name changes in Claude")
    config = server.get("config") or {}
    if (
        server["name"] == WORKFLOW_SERVER
        or not isinstance(config, dict)
        or config.get("type") != "stdio"
    ):
        raise PermissionError("This MCP App requires its original local stdio server")
    registration = hashlib.sha256(
        json.dumps([server.get("scope"), config], sort_keys=True).encode()
    ).hexdigest()
    return server, tool, registration


async def observe(worker: ClaudeWorker, message: dict, turn: str, item: str, parts: Any) -> None:
    if (
        not REQUIRED <= worker.mcp_app_capabilities
        or not isinstance(parts, list)
        or not turn
        or message.get("parent_tool_use_id")
        or message.get("agent_id")
        or message.get("isReplay")
    ):
        return
    history = worker.terminal.review_view.history
    if history is None or history.native != worker.thread_id:
        return
    if message["type"] == "assistant":
        for part in parts:
            if (
                isinstance(part, dict)
                and part.get("type") == "tool_use"
                and isinstance(name := part.get("name"), str)
                and name.startswith("mcp__")
                and not name.startswith(f"mcp__{WORKFLOW_SERVER}__")
                and isinstance(call := part.get("id"), str)
                and isinstance(args := part.get("input"), dict)
            ):
                worker.mcp_app_calls[call] = (turn, name, args)
        return
    results = [
        (i, part)
        for i, part in enumerate(parts)
        if isinstance(part, dict) and part.get("type") == "tool_result"
    ]
    for index, part in results:
        call = part.get("tool_use_id")
        if not isinstance(call, str):
            continue
        selected = worker.mcp_app_calls.pop(call, None)
        if not selected or selected[0] != turn or part.get("is_error") or len(results) != 1:
            continue
        try:
            async with asyncio.timeout(20):
                _, name, arguments = selected
                server, tool, registration = await _tool(worker, name)
                uri, _ = _ui(tool)
                if not uri:
                    continue
                _, resource = await _claude_controls._request(
                    worker, "mcp_read_resource", serverName=server["name"], uri=uri
                )
                raw = message.get("tool_use_result")
                raw = raw if isinstance(raw, dict) else {"content": part.get("content")}
                if raw.get("isError") is True:
                    continue
                from ._mcp_apps import retain

                retain(
                    history,
                    turn=turn,
                    item=f"{item}/{index}",
                    call=call,
                    server=server["name"],
                    tool=tool["name"],
                    uri=uri,
                    arguments=arguments,
                    result=_result(raw),
                    contents=resource["contents"],
                    registration=registration,
                )
        except Exception:
            # Failure to capture an optional document leaves the ordinary tool result visible.
            continue


async def request(worker: ClaudeWorker, source: dict, method: str, params: dict) -> dict:
    if source["native"] != worker.thread_id:
        raise PermissionError("The selected Claude conversation changed")
    prefix = _prefix(source["server"])
    server, original, registration = await _tool(worker, prefix + _name(source["tool"]))
    if (
        server["name"] != source["server"]
        or original["name"] != source["tool"]
        or registration != source.get("registration")
        or _ui(original)[0] != source["resourceUri"]
    ):
        raise PermissionError("The original MCP App registration changed")
    if method == "resources/read":
        uri = params["uri"]
        if not isinstance(uri, str) or not uri.startswith("ui://") or len(uri) > 4096:
            raise PermissionError("Claude MCP resource reads require a ui:// URI")
        # This release exposes tool resource URIs in mcp_status, without a
        # native control to enumerate resources for the selected server.
        if uri != source["resourceUri"]:
            raise PermissionError("This URI was not exposed by the selected MCP App tool")
        _, resource = await _claude_controls._request(
            worker, "mcp_read_resource", serverName=server["name"], uri=uri
        )
        return resource
    if method not in ("tools/info", "tools/call", "app/authorize"):
        raise PermissionError("Unsupported MCP App request")
    name = source["tool"] if method == "app/authorize" else params["name"]
    matches = [tool for tool in server["tools"] if _name(tool["name"]) == _name(name)]
    if name != _name(name) or len(matches) != 1 or matches[0]["name"] != name:
        raise PermissionError("Claude did not identify one MCP tool with that name")
    tool = matches[0]
    _, app_visible = _ui(tool)
    _, policy = await _claude_controls._request(worker, "list_permission_rules")
    state = policy.get("state")
    rules = state.get("rules") if isinstance(state, dict) else None
    if not isinstance(rules, list):
        raise ValueError("Claude MCP permission rules could not be read")
    qualified = prefix + name
    allowed = False
    blocked = False
    for rule in rules:
        if (
            not isinstance(rule, dict)
            or rule.get("behavior") not in ("allow", "ask", "deny")
            or not isinstance(rule.get("rule"), str)
            or not isinstance(rule.get("notInEffect", False), bool)
        ):
            raise ValueError("Claude returned an incomplete MCP permission rule")
        if rule.get("notInEffect"):
            continue
        spelling, conditional, _ = rule["rule"].partition("(")
        if rule["behavior"] == "allow":
            # Only an unconditional native tool or server grant admits a call.
            allowed |= not conditional and spelling in (qualified, prefix[:-2], prefix + "*")
        elif spelling == prefix[:-2] or fnmatchcase(qualified, spelling):
            blocked = True
    annotations = tool.get("annotations")
    read_only = isinstance(annotations, dict) and annotations.get("readOnly") is True
    checked = "mcp_call_check_permissions_v1" in worker.mcp_app_capabilities
    admitted = app_visible and read_only and checked and allowed and not blocked
    if method == "app/authorize":
        if not admitted:
            raise PermissionError("The originating MCP App no longer has its local grant")
        return {}
    if method == "tools/info":
        return {"callable": admitted, "readOnly": read_only and not blocked}
    if not admitted:
        raise PermissionError("The current Claude policy does not grant this read-only app call")
    _, result = await _claude_controls._request(
        worker,
        "mcp_call",
        tool=prefix + _name(name),
        arguments=params["arguments"],
        result_not_for_model=True,
        check_permissions=True,
        **(
            {"soft_error_result": True}
            if "mcp_call_soft_error_result_v1" in worker.mcp_app_capabilities
            else {}
        ),
    )
    return _result(result)
