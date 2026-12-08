"""Dispatch lightweight commands before loading the agent session and its SDK."""
import sys

from ._protocol import EXECUTION_BACKEND, PASSAGE_PROTOCOL, SESSION_PROTOCOL


def main() -> None:
    if len(sys.argv) == 3 and sys.argv[1] == "--check-codex-writer":
        from ._codex_writer_check import main as check_writer

        return check_writer(sys.argv[2])
    if sys.argv[1:2] == ["--project-actions"]:
        from ._project_action_runs import main as project_actions

        return project_actions(sys.argv[2:])
    if sys.argv[1:2] == ["--pull-watch-catalog"]:
        from ._pull_watch import watch_catalog

        return watch_catalog(sys.argv[2:])
    if sys.argv[1:2] == ["--reference-catalog"]:
        from ._conversations import catalog_main

        return catalog_main(sys.argv[2:])
    if sys.argv[1:] == ["--workflow-output-tool"]:
        from ._workflow_mcp import run_tool

        run_tool()
        return
    if len(sys.argv) == 4 and sys.argv[1:3] == ["--inspect-worktree-layout", "--cwd"]:
        import json

        from ._worktree_layout import inspect_commands

        print(json.dumps(inspect_commands(sys.argv[3])))
        return
    if len(sys.argv) == 2:
        protocol = {
            "--managed-execution": EXECUTION_BACKEND,
            "--passage-protocol": PASSAGE_PROTOCOL,
            "--session-protocol": SESSION_PROTOCOL,
        }.get(sys.argv[1])
        if protocol is not None:
            print(protocol)
            return
    from .worker import main as run_worker

    run_worker()


if __name__ == "__main__":
    main()
