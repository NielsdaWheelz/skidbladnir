"""Native tool calls on the verified root turn can manage that app thread's local links."""

from __future__ import annotations

import re
from pathlib import Path
from typing import TYPE_CHECKING, Any
from urllib.parse import urlsplit
from uuid import NAMESPACE_URL, uuid5

from ._thread_pulls import thread_pulls

if TYPE_CHECKING:
    from .worker import Worker

TOOLS = (
    "list_thread_pull_requests", "link_pull_request", "link_pull_requests", "unlink_pull_request",
    "unlink_pull_requests", "watch_pull_request", "unwatch_pull_request",
)
_REPO = r"[A-Za-z0-9_-]+/[A-Za-z0-9._-]+"
_URL = re.compile(rf"https://github\.com/({_REPO})/pull/([1-9][0-9]*)")


def address(args: dict, cwd: Path) -> str:
    if "url" in args:
        result = args["url"]
    else:
        repo = args.get("repository")
        if repo is None:
            from ._worktree_layout import optional_git
            origin = optional_git(cwd, "remote", "get-url", "origin") or ""
            if origin.startswith("git@github.com:"):
                origin = "ssh://git@github.com/" + origin[len("git@github.com:"):]
            parsed = urlsplit(origin)
            if parsed.hostname != "github.com" or parsed.scheme not in ("https", "ssh") or parsed.query or parsed.fragment:
                raise ValueError("Choose a GitHub pull request URL or give its repository and number.")
            repo = parsed.path.strip("/").removesuffix(".git")
        if not isinstance(repo, str) or type(args.get("number")) is not int or args.get("host", "github.com") != "github.com":
            raise ValueError("Choose a GitHub pull request URL or give its repository and number.")
        result = f"https://github.com/{repo}/pull/{args['number']}"
    match = _URL.fullmatch(result) if isinstance(result, str) and len(result) <= 2048 else None
    if match is None or match[1].rsplit("/", 1)[-1] in (".", "..") or len(match[2]) > 10:
        raise ValueError("Use a canonical GitHub pull request URL.")
    return result


def native_pulls(worker: Worker, op: str, args: dict, root: str, call: str) -> dict[str, Any]:
    provider, row, history = worker.provider, worker.conversation.row, worker.conversation.history
    if (history is None or history.native != provider.thread_id or not provider.review_workspace
            or row["cwd"] != provider.review_workspace
            or args.get("threadId", row["thread"]) != row["thread"]
            or args.get("environmentId", row["environment"]) != row["environment"]):
        return {"error": "The calling app conversation or checkout changed."}
    cwd = Path(row["cwd"])
    ident = str(uuid5(NAMESPACE_URL, "/".join((row["environment"], row["thread"], history.native, root, call))))
    command: dict[str, Any] = {}
    invalid: list[str] = []
    try:
        if op == "link_pull_requests":
            urls = args.get("urls")
            if not isinstance(urls, list) or not 1 <= len(urls) <= 100:
                raise ValueError("Choose between one and 100 pull request URLs.")
            selected = []
            for url in urls:
                try:
                    selected.append(address({"url": url}, cwd))
                except ValueError:
                    invalid.append(url)
            command = {"id": ident, "operation": "linkMany", "reference": urls, "urls": selected}
        elif op == "unlink_pull_requests":
            states = args.get("states")
            if not isinstance(states, list) or not states or not set(states) <= {"open", "closed", "merged"}:
                raise ValueError("Choose the saved pull request states to unlink.")
            command = {"id": ident, "operation": "unlinkStates", "reference": states, "states": states}
        elif op != "list_thread_pull_requests":
            url = address(args, cwd)
            command = {"id": ident, "operation": op.removesuffix("_pull_request"), "url": url,
                       "reference": url, "until": args.get("until", "")}
        result = thread_pulls(worker.results, row, command)
        if result.get("conflict"):
            raise ValueError("This native tool call already belongs to a different selection.")
        # Browsing from a native turn can return selected addresses and fixed state.
        # The human's explicit excerpt attachment is the route for third-party prose.
        rows = [{"url": link["url"], "number": link["number"], "state": (link.get("snapshot") or {}).get("state"),
                 "watchUntil": link.get("watchUntil")} for link in result["linked"]]
        reply: dict[str, Any] = {"pullRequests": rows, **result.get("outcome", {})}
        if op == "link_pull_requests":
            reply["invalidUrls"] = invalid
        return reply
    except (OSError, ValueError) as exc:
        return {"error": str(exc)}
