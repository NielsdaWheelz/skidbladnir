"""Native stdio transport for tools scoped to one managed conversation."""

import asyncio
import json as codec
import os
from typing import Annotated, Any

from mcp.server.fastmcp import Context, FastMCP
from mcp.types import CallToolResult, ImageContent, TextContent, ToolAnnotations
from pydantic import Field

from . import _sent_message
from ._workflow_output import HANDOFF, MAX_CHARS, NAME, SERVER, STATUS


def run_tool() -> None:
    socket, key = os.environ["SKID_WORKFLOW_SOCKET"], os.environ["SKID_WORKFLOW_CALLER"]
    server = FastMCP(SERVER)

    # The provider supplies the calling thread, root and tool call outside the
    # tool arguments. Claude's worker also matches them to its native hook.
    async def invoke(op: str, args: dict[str, Any], ctx: Context) -> dict[str, Any]:
        raw = ctx.request_context.meta
        meta = raw.model_dump(exclude_none=True) if raw is not None else {}
        notice = meta.get("x-codex-turn-metadata", {})
        request = {
            "op": op,
            "caller": key,
            "native": meta.get("threadId"),
            "root": notice.get("turn_id") if isinstance(notice, dict) else None,
            "call": meta.get("callId") or meta.get("claudecode/toolUseId"),
            **args,
        }
        # A 1600 by 4000 PNG can exceed the ordinary 64 KiB tool receipt.
        reply_limit = 36 << 20 if op == "html_preview" else 64 << 10
        reader, writer = await asyncio.open_unix_connection(socket, limit=reply_limit)
        try:
            writer.write(codec.dumps(request, ensure_ascii=False).encode() + b"\n")
            await writer.drain()
            reply = codec.loads(await reader.readline())
            if "error" in reply:
                raise ValueError(reply["error"])
            return reply
        finally:
            writer.close()
            await writer.wait_closed()

    @server.tool(
        NAME,
        description="Return this turn's requested result as JSON text matching its schema. A rejection tells you what to correct.",
        annotations=ToolAnnotations(readOnlyHint=True, destructiveHint=False, openWorldHint=False),
    )
    async def submit(
        json: Annotated[str, Field(max_length=MAX_CHARS)], ctx: Context
    ) -> dict[str, str]:
        reply = await invoke("workflow-output", {"json": json}, ctx)
        if "runId" not in reply:
            raise ValueError("The workflow result was not accepted.")
        return {"runId": reply["runId"]}

    @server.tool(
        _sent_message.NAME,
        description=(
            "Show the user a Markdown message in this thread, exactly as written, before your turn ends. "
            "Use it for content the user must read in full mid-turn. Don't repeat it in your reply."
        ),
        annotations=ToolAnnotations(
            readOnlyHint=True, destructiveHint=False, idempotentHint=False, openWorldHint=False
        ),
        meta={"anthropic/alwaysLoad": True},
    )
    def send_to_user(
        message: Annotated[
            str, Field(min_length=1, max_length=_sent_message.LIMIT, description="Markdown, shown verbatim.")
        ],
    ) -> dict[str, str]:
        return _sent_message.publish(message)

    @server.tool(
        "html_preview",
        description=(
            "Check a self-contained HTML page before publishing. Returns a PNG, measured height, "
            "console messages and missing images. Pass inline html, or a path in full access."
        ),
        annotations=ToolAnnotations(readOnlyHint=True, destructiveHint=False, idempotentHint=True, openWorldHint=True),
        meta={"anthropic/alwaysLoad": True},
    )
    async def html_preview(
        ctx: Context, html: Annotated[str | None, Field(min_length=1, max_length=512000, description="Inline HTML, up to 512000 UTF-16 units.")] = None,
        path: str | None = None, width: int | None = None, appearance: str | None = None,
    ) -> CallToolResult:
        args = {"html": html, "path": path, "width": width, "appearance": appearance}
        reply = await invoke("html_preview", {"arguments": {k: v for k, v in args.items() if v is not None}}, ctx)
        png = reply.pop("png")
        reply["screenshot"] = {"width": reply["width"], "height": reply["capturedHeight"], "mimeType": "image/png"}
        # Codex sends structuredContent alone when present. Keep both parts in content
        # so either provider receives the measured page and the same screenshot.
        return CallToolResult(content=[
            TextContent(type="text", text=codec.dumps(reply)),
            ImageContent(type="image", data=png, mimeType="image/png"),
        ])

    @server.tool(
        "html_render",
        description=(
            "Show a finished, self-contained HTML chart, diagram or mockup in this conversation. "
            "Use inline styles and scripts. Local images at absolute paths are embedded. "
            "Pass html or, in full access, an absolute HTML path. Use content or fixed heights."
        ),
        annotations=ToolAnnotations(readOnlyHint=True, destructiveHint=False, idempotentHint=False, openWorldHint=True),
        meta={"anthropic/alwaysLoad": True},
    )
    async def html_render(
        ctx: Context, title: Annotated[str, Field(min_length=1, max_length=200, description="Page title, up to 200 UTF-16 units.")], height: int,
        html: Annotated[str | None, Field(min_length=1, max_length=512000, description="Inline HTML, up to 512000 UTF-16 units.")] = None, path: str | None = None,
    ) -> dict[str, Any]:
        args = {"title": title, "height": height, "html": html, "path": path}
        return await invoke("html_render", {"arguments": {k: v for k, v in args.items() if v is not None}}, ctx)

    from ._pull_mcp import register
    register(server, invoke)

    @server.tool(
        STATUS,
        description="Show this thread's project, attached worktree, branch and move result. Pass requestId to inspect an earlier move.",
        annotations=ToolAnnotations(readOnlyHint=True, destructiveHint=False, openWorldHint=False),
    )
    async def status(ctx: Context, requestId: str | None = None) -> dict[str, Any]:
        args = {"requestId": requestId} if requestId is not None else {}
        return await invoke(STATUS, {"arguments": args}, ctx)

    @server.tool(
        HANDOFF,
        description="Move this conversation into a new worktree on branch. Call last and end your turn. Supply continuationPrompt to resume work there.",
        annotations=ToolAnnotations(readOnlyHint=False, destructiveHint=True, openWorldHint=True),
    )
    async def handoff(
        branch: str,
        ctx: Context,
        baseRef: str | None = None,
        startFromOrigin: bool | None = None,
        runSetupScript: bool | None = None,
        continuationPrompt: Annotated[str | None, Field(json_schema_extra={"maxLength": 120_000})] = None,
    ) -> dict[str, Any]:
        args = {
            "branch": branch,
            "baseRef": baseRef,
            "startFromOrigin": startFromOrigin,
            "runSetupScript": runSetupScript,
            "continuationPrompt": continuationPrompt,
        }
        return await invoke(
            HANDOFF, {"arguments": {k: v for k, v in args.items() if v is not None}}, ctx
        )

    server.run()
