"""Native stdio transport for a session’s workflow output tool."""

import asyncio
import json as codec
import os
from typing import Annotated

from mcp.server.fastmcp import Context, FastMCP
from mcp.types import ToolAnnotations
from pydantic import Field

from ._workflow_output import MAX_CHARS, NAME, SERVER


def run_tool() -> None:
    socket, key = os.environ["SKID_WORKFLOW_SOCKET"], os.environ["SKID_WORKFLOW_CALLER"]
    server = FastMCP(SERVER)

    # The native readers instantiate their own context; no caller-selected thread
    # or run id is accepted in the model's tool arguments.
    async def submit(
        json: Annotated[str, Field(max_length=MAX_CHARS)], ctx: Context
    ) -> dict[str, str]:
        raw = ctx.request_context.meta
        meta = raw.model_dump(exclude_none=True) if raw is not None else {}
        notice = meta.get("x-codex-turn-metadata", {})
        request = {
            "op": "workflow-output",
            "caller": key,
            "json": json,
            "native": meta.get("threadId"),
            "root": notice.get("turn_id") if isinstance(notice, dict) else None,
            "call": meta.get("callId") or meta.get("claudecode/toolUseId"),
        }
        reader, writer = await asyncio.open_unix_connection(socket)
        try:
            writer.write(codec.dumps(request, ensure_ascii=False).encode() + b"\n")
            await writer.drain()
            reply = codec.loads(await reader.readline())
            if "runId" not in reply:
                raise ValueError(reply.get("error", "The workflow result was not accepted."))
            return {"runId": reply["runId"]}
        finally:
            writer.close()
            await writer.wait_closed()

    server.tool(
        NAME,
        description="Return this turn's requested result as JSON text matching its schema. A rejection tells you what to correct.",
        annotations=ToolAnnotations(readOnlyHint=True, destructiveHint=False, openWorldHint=False),
    )(submit)
    server.run()
