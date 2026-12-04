"""MCP App reads and tool calls through the owning Codex thread's MCP connection."""

from __future__ import annotations

import asyncio
import sqlite3
from typing import TYPE_CHECKING, Any
from uuid import uuid4

from .codex_app_server import CodexAppServerResponseError
from .errors import (
    AgentRuntimeDefect,
    AgentRuntimeError,
    InvalidAgentRequest,
    UnsupportedCapability,
)

if TYPE_CHECKING:
    from ._worker_codex import CodexWorker


def _object(value: object) -> dict[str, Any]:
    if not isinstance(value, dict):
        raise UnsupportedCapability("Codex reported malformed MCP metadata")
    return value


def completed(worker: CodexWorker, row: dict[str, Any], item: dict[str, Any]) -> None:
    if (
        item.get("type") != "mcpToolCall"
        or item.get("status") != "completed"
        or item.get("error") is not None
    ):
        return
    ui, app = item.get("mcpAppUi") or {}, item.get("appContext") or {}
    uri = ui.get("resourceUri") or item.get("mcpAppResourceUri") or app.get("resourceUri")
    result, arguments = item.get("result"), item.get("arguments")
    if (
        not isinstance(uri, str)
        or not uri.startswith("ui://")
        or not isinstance(result, dict)
        or result.get("isError") is True
        or not isinstance(arguments, dict)
    ):
        return
    history = worker.view.history
    if history is None or history.native != worker.thread_id:
        return
    turn = row["source"]["turn"]
    key = (item.get("environmentId"), item["server"])
    registration = worker.app_connections.setdefault(key, str(uuid4()))
    source = {
        "registration": registration,
        "native": worker.thread_id,
        "server": item["server"],
        "serverEnvironment": item.get("environmentId"),
        "tool": item["tool"],
        "resourceUri": uri,
        "item": item["id"],
    }
    if len(worker.app_captures) >= 32:
        return

    async def capture() -> None:
        from . import _mcp_apps

        try:
            async with asyncio.timeout(20):
                response = await request(worker, source, "resources/read", {"uri": uri})
                # No await between checking the owner, committing, and refreshing the row.
                if worker.view.history is not history or history.native != source["native"]:
                    return
                if _mcp_apps.retain(
                    history,
                    turn=turn,
                    item=item["id"],
                    server=item["server"],
                    tool=item["tool"],
                    uri=uri,
                    arguments=arguments,
                    result=result,
                    contents=response["contents"],
                    environment=item.get("environmentId"),
                    registration=registration,
                ):
                    worker.view.observe(row, retain=False, conversation=worker.thread_id)
                    worker.terminal.changed()
        except (
            TimeoutError,
            CodexAppServerResponseError,
            AgentRuntimeError,
            AgentRuntimeDefect,
            sqlite3.Error,
            OSError,
            ValueError,
        ):
            # The originating tool result remains available when its presentation cannot be read.
            return

    task = asyncio.create_task(capture())
    worker.app_captures[task] = turn
    task.add_done_callback(worker.app_captures.pop)


async def request(
    worker: CodexWorker, source: dict[str, Any], method: str, params: dict[str, Any]
) -> dict[str, Any]:
    if source["native"] != worker.thread_id or not worker.connected:
        raise UnsupportedCapability("The original Codex thread is unavailable")
    server = source["server"]
    if method not in ("resources/read", "tools/info", "tools/call", "app/authorize"):
        raise InvalidAgentRequest("Unknown MCP App method")
    scope = {"threadId": worker.thread_id}
    environment = source.get("serverEnvironment")
    if environment is not None:
        scope["environmentId"] = environment

    def require_connection() -> None:
        if (
            not source.get("registration")
            or worker.app_connections.get((environment, server)) != source["registration"]
        ):
            raise UnsupportedCapability("The originating MCP connection has ended")

    require_connection()
    # Codex has no single-key policy query. Inspect only this registration from
    # the effective workspace configuration; no configuration leaves the worker.
    config = await worker.client.request("config/read", {"cwd": worker.effective["cwd"]})
    registered = _object(_object(_object(config).get("config")).get("mcp_servers") or {}).get(
        server
    )
    if (
        not isinstance(registered, dict)
        or not isinstance(registered.get("command"), str)
        or registered.get("url")
    ):
        raise PermissionError("This MCP App has no confirmed local stdio registration")
    if registered.get("enabled", True) is not True:
        raise PermissionError("The MCP server is disabled")
    status = await worker.client.request(
        "mcpServerStatus/list",
        {
            **scope,
            "serverName": server,
            "detail": "full"
            if method == "resources/read" and params.get("uri") != source["resourceUri"]
            else "toolsAndAuthOnly",
        },
        mcp_app=True,
        on_write=require_connection,
    )
    rows = status.get("data") if isinstance(status, dict) else None
    if not isinstance(rows, list) or len(rows) != 1:
        raise UnsupportedCapability("The original MCP server is unavailable")
    entry = rows[0]
    if (
        not isinstance(entry, dict)
        or entry.get("name") != server
        or entry.get("environmentId") != environment
        or entry.get("runtimeStatus") != "connected"
        or entry.get("httpOrigin", "") is not None
    ):
        raise UnsupportedCapability("The original local MCP server is unavailable")
    require_connection()
    if entry.get("toolsError") is not None:
        raise UnsupportedCapability("The MCP server could not report its tools")
    tools = _object(entry.get("tools"))
    if method == "resources/read":
        uri = params.get("uri")
        resources = entry.get("resources")
        if not isinstance(resources, list):
            raise UnsupportedCapability("Codex reported a malformed MCP resource catalog")
        # A tool's own UI resource can be declared solely on the descriptor.
        if not isinstance(uri, str) or (
            uri != source["resourceUri"]
            and not any(_object(r).get("uri") == uri for r in resources)
        ):
            raise PermissionError("The MCP server does not expose that resource")
        answer = await worker.client.request(
            "mcpServer/resource/read",
            {
                **scope,
                "server": server,
                "originCallId": source.get("call") or source["item"],
                "uri": uri,
            },
            mcp_app=True,
            on_write=require_connection,
        )
        if isinstance(answer, dict) and isinstance(answer.get("contents"), list):
            if answer.get("originCallId") not in (None, source.get("call") or source["item"]):
                raise UnsupportedCapability("Codex read from a different originating call")
            return {"contents": answer["contents"]}
    else:
        name = source["tool"] if method == "app/authorize" else params.get("name")
        if not isinstance(name, str) or not name:
            raise InvalidAgentRequest("An MCP App tool name is required")
        tool = tools.get(name)
        descriptor = _object(tool or {})
        annotations = _object(descriptor.get("annotations") or {})
        meta = _object(descriptor.get("_meta") or {})
        ui = meta.get("ui", {})
        visibility = ui.get("visibility") if isinstance(ui, dict) else []
        exposed = tool is not None and (
            visibility is None or isinstance(visibility, list) and "app" in visibility
        )
        read_only = annotations.get("readOnlyHint") is True
        # An unscoped config entry cannot prove an environment/plugin's approval policy.
        overrides = _object(registered.get("tools") or {})
        override = _object(overrides.get(name) or {})
        mode = (
            override.get("approval_mode") or registered.get("default_tools_approval_mode") or "auto"
        )
        allowed = registered.get("enabled_tools")
        denied = registered.get("disabled_tools")
        for names in (allowed, denied):
            if names is not None and (
                not isinstance(names, list) or any(not isinstance(n, str) for n in names)
            ):
                raise UnsupportedCapability("Codex reported a malformed MCP tool policy")
        callable_ = (
            exposed
            and read_only
            and environment is None
            and entry.get("pluginId") is None
            and mode in ("auto", "approve", "writes")
            and (allowed is None or name in allowed)
            and name not in (denied or [])
        )
        if method == "app/authorize":
            uri = ui.get("resourceUri") if isinstance(ui, dict) else None
            uri = uri or meta.get("ui/resourceUri") or meta.get("openai/outputTemplate")
            if not callable_ or uri != source["resourceUri"]:
                raise PermissionError("The originating MCP App no longer has its local grant")
            return {}
        if method == "tools/info":
            info: dict[str, Any] = {"callable": callable_, "readOnly": read_only and exposed}
            if exposed and isinstance(title := annotations.get("title"), str):
                info["title"] = title
            return info
        if not callable_:
            raise PermissionError("This MCP App can call only exposed read-only tools")
        arguments = params.get("arguments", {})
        if not isinstance(arguments, dict):
            raise InvalidAgentRequest("MCP tool arguments must be an object")
        answer = await worker.client.request(
            "mcpServer/tool/call",
            {
                **scope,
                "server": server,
                "tool": name,
                "arguments": arguments,
            },
            mcp_app=True,
            on_write=require_connection,
        )
        if isinstance(answer, dict) and isinstance(answer.get("content"), list):
            return {
                key: answer[key]
                for key in ("content", "structuredContent", "_meta", "isError")
                if answer.get(key) is not None
            }
    raise UnsupportedCapability("Codex did not return an MCP result")
