"""Pull request controls offered on the calling app conversation's native MCP connection."""

from typing import Literal

from mcp.server.fastmcp import Context, FastMCP
from mcp.types import ToolAnnotations


def register(server: FastMCP, invoke) -> None:
    def annotations(*, read=False, remove=False):
        return ToolAnnotations(readOnlyHint=read, destructiveHint=remove, idempotentHint=True, openWorldHint=False)

    def single(name: str, description: str, *, remove=False):
        @server.tool(name, description=description, annotations=annotations(remove=remove))
        async def on_pr(ctx: Context, url: str | None = None, repository: str | None = None, number: int | None = None) -> dict:
            args = {k: v for k,v in {"url":url, "repository":repository, "number":number}.items() if v is not None}
            return await invoke(name, {"arguments": args}, ctx)

    single("link_pull_request", "Save a GitHub pull request on this thread. Linking does not watch it or send a message.")
    single("unlink_pull_request", "Remove this thread's saved pull request and stop its watch.", remove=True)
    single("unwatch_pull_request", "Stop this thread's pull request watch. The link stays saved.")
    @server.tool("watch_pull_request", description="Watch a pull request on this thread. Only new status will wake the agent. Choose until checks finish or until merged or closed.", annotations=annotations())
    async def watch(ctx: Context, url: str | None = None, repository: str | None = None, number: int | None = None, until: Literal["checks","merged"] | None = None) -> dict:
        args = {k:v for k,v in {"url":url,"repository":repository,"number":number,"until":until}.items() if v is not None}
        return await invoke("watch_pull_request", {"arguments": args}, ctx)

    @server.tool("list_thread_pull_requests", description="Read this thread's saved pull request addresses, status and watches.", annotations=annotations(read=True))
    async def linked(ctx: Context) -> dict:
        return await invoke("list_thread_pull_requests", {"arguments": {}}, ctx)

    @server.tool("link_pull_requests", description="Save several GitHub pull request URLs on this thread.", annotations=annotations())
    async def link_many(ctx: Context, urls: list[str]) -> dict:
        return await invoke("link_pull_requests", {"arguments": {"urls": urls}}, ctx)

    @server.tool("unlink_pull_requests", description="Unlink this thread's pull requests whose saved state matches. Links with unknown state stay.", annotations=annotations(remove=True))
    async def unlink_many(ctx: Context, states: list[Literal["open","closed","merged"]]) -> dict:
        return await invoke("unlink_pull_requests", {"arguments": {"states": states}}, ctx)
