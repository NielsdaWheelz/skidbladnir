"""Prepare the same project's worktree before releasing the current writer."""

import argparse
import asyncio
import json
import os
from pathlib import Path

from . import _worktrees
from ._retained_conversations import scope
from .errors import LaunchRefused


def main(argv: list[str]) -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("results", type=Path)
    parser.add_argument("provider", choices=("codex", "claude"))
    parser.add_argument("--expected-account", required=True)
    parser.add_argument("--account-home", type=Path, required=True)
    parser.add_argument("--id", required=True)
    parser.add_argument("--socket", required=True)
    parser.add_argument("--thread", required=True)
    parser.add_argument("--cwd", type=Path, required=True)
    parser.add_argument("--move", required=True)
    parser.add_argument("--track", type=Path, action="append", default=[])
    parser.add_argument("--discard", action="store_true")
    args = parser.parse_args(argv)
    account = scope(args.provider.title(), args.account_home)
    if account != args.expected_account or args.cwd.resolve(strict=True) != args.cwd:
        raise ValueError("source account or project changed")
    move = json.loads(args.move)
    if args.discard:
        removed = _worktrees.discard(args.results, args.socket, args.id)
        reply = {"state": "removed" if removed else "retained"}
    else:
        try:
            if _worktrees.attachment(args.results, args.thread, args.cwd):
                raise LaunchRefused("already_in_worktree")
            cwd = asyncio.run(
                _worktrees.prepare(
                    args.results,
                    args.socket,
                    args.id,
                    args.cwd,
                    provider=args.provider,
                    account=account,
                    branch=move["branch"],
                    base_ref=move.get("baseRef"),
                    start_from_origin=move.get("startFromOrigin", True),
                    tracked_roots=args.track,
                    require_current_branch=True,
                )
            )
            if args.provider == "claude":
                os.environ["CLAUDE_CONFIG_DIR"] = str(args.account_home)
            try:
                roots = _worktrees.external_roots(
                    args.results, args.socket, args.id, check_trust=args.provider == "claude"
                )
            except LaunchRefused:
                if not _worktrees.discard(args.results, args.socket, args.id):
                    raise LaunchRefused(f"worktree retained at {cwd}: trust unavailable") from None
                raise
            reply = {"state": "allocated", "cwd": str(cwd), "directories": list(map(str, roots))}
        except LaunchRefused as error:
            reply = {"state": "refused", "reason": error.code}
    print(json.dumps(reply))
