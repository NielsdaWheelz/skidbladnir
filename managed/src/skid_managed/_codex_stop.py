"""The native turn ancestry and terminal identity used by the public Codex Stop action."""

from __future__ import annotations

import asyncio
from dataclasses import dataclass, field
from typing import TYPE_CHECKING, Any
from weakref import WeakValueDictionary

from ._codex_worker_controls import background_terminals
from .codex_app_server import CodexAppServerResponseError, spawned_threads
from .errors import ProtocolDefect

if TYPE_CHECKING:
    from ._worker_codex import CodexWorker
    from .worker import Outcome


@dataclass(eq=False)
class StopTurn:
    thread: str
    turn: str
    commands: set[str] = field(default_factory=set)
    legacy_processes: set[str] = field(default_factory=set)
    unknown_legacy_command: bool = False
    children: dict[tuple[str, str], StopTurn] = field(default_factory=dict)
    awaiting: set[str] = field(default_factory=set)
    partial_history: bool = False
    native_root: str | None = None
    stopped: bool = False


class Lineage:
    def __init__(self) -> None:
        # Active turns and their ancestors retain only the ids needed to stop
        # their work. The index itself never keeps a finished subtree alive.
        self.turns: WeakValueDictionary[tuple[str, str], StopTurn] = WeakValueDictionary()
        self.owners: dict[str, tuple[str, str]] = {}
        self.stopped: dict[str, StopTurn] = {}
        self.births: dict[str, StopTurn] = {}
        self.late_tasks: set[asyncio.Task[None]] = set()

    def start(self, worker: CodexWorker, scope: StopTurn, native_root: str | None) -> None:
        key = (scope.thread, scope.turn)
        self.turns[key] = scope
        if self.stopped.get(scope.thread) is not scope:
            self.stopped.pop(scope.thread, None)
        scope.native_root = native_root
        parent = worker.client.children.get(scope.thread)
        if parent is None:
            return
        # Stable T3 rebinds a child when a new native turn starts on it.
        # Freeze that edge per turn, so an old terminal cannot change owners.
        owner = self.owners.get(scope.thread)
        ancestor = self.births.get(scope.thread)
        if ancestor is None:
            parents = [t.scope for t in worker._active.values() if t.thread == parent]
            if len(parents) > 1:
                parents = [
                    t for t in parents if native_root and native_root in (t.turn, t.native_root)
                ]
                if len(parents) != 1:
                    return
            if parents and (
                owner or native_root in (parents[0].turn, parents[0].native_root) and native_root
            ):
                ancestor = parents[0]
            elif owner:
                ancestor = self.turns.get(owner)
        if ancestor is None or ancestor.thread != parent:
            return
        if native_root not in (None, scope.turn, ancestor.turn, ancestor.native_root):
            return
        self.owners[scope.thread] = (parent, ancestor.turn)
        self.births.pop(scope.thread, None)
        ancestor.awaiting.discard(scope.thread)
        if key not in ancestor.children:
            ancestor.children[key] = scope
            if ancestor.stopped:
                self.later(worker, scope)

    def item(
        self, worker: CodexWorker, scope: StopTurn, item: dict[str, Any], *, legacy: bool = False
    ) -> None:
        if item.get("type") == "commandExecution":
            # write_stdin on an older command targets its existing process. It
            # does not transfer ownership of that process to the current turn.
            if item.get("source") == "unifiedExecInteraction":
                return
            key = item["id"]
            if not (legacy and key.startswith("item-") and key[5:].isdecimal()):
                scope.commands.add(key)
            elif (
                item.get("status") == "inProgress"
                and isinstance(process := item.get("processId"), str)
                and process
            ):
                # In legacy history only, the native terminal handle survives
                # while its original item id has been replaced by a position.
                scope.legacy_processes.add(process)
            elif item.get("status") == "inProgress":
                scope.unknown_legacy_command = True
            return
        if item.get("type") == "subAgentActivity" and item.get("kind") == "started":
            children = [item.get("agentThreadId")]
        else:
            children = spawned_threads(scope.thread, item)
        for child in children:
            if not isinstance(child, str) or not child or child in self.owners:
                continue
            if worker.client.children.get(child, scope.thread) != scope.thread:
                continue
            self.owners[child] = (scope.thread, scope.turn)
            scope.awaiting.add(child)
            self.births[child] = scope
            # thread/turn started can precede the spawning call's completion.
            for active in worker._active.values():
                if active.thread == child and worker.client.children.get(child) == scope.thread:
                    self.start(worker, active.scope, active.scope.native_root)

    def later(
        self,
        worker: CodexWorker,
        scope: StopTurn,
        *,
        completion: asyncio.Future[Outcome] | None = None,
    ) -> None:
        async def finish() -> None:
            try:
                if (
                    completion is not None
                    and (await asyncio.shield(completion)).state != "interrupted"
                ):
                    return
                await contain(worker, scope, interrupt=completion is None)
            except Exception:
                worker.view.note_gap("stop_containment_unconfirmed")
                worker.terminal.changed()

        task = asyncio.create_task(finish())
        self.late_tasks.add(task)
        task.add_done_callback(self.late_tasks.discard)


def _unloaded(error: CodexAppServerResponseError, thread: str) -> bool:
    return error.code == -32600 and error.detail in (
        f"thread not found: {thread}",
        f"thread not loaded: {thread}",
    )


async def _terminate(worker: CodexWorker, thread: str, process: str, item: str) -> None:
    try:
        reply = await worker.client.request(
            "thread/backgroundTerminals/terminate", {"threadId": thread, "processId": process}
        )
        if not isinstance(reply, dict) or type(reply.get("terminated")) is not bool:
            raise ProtocolDefect("Codex did not confirm the terminal stop")
        if not reply["terminated"]:
            remaining = await background_terminals(worker.client, thread)
            if remaining.get(process) == item:
                raise ProtocolDefect("Codex still reports the selected terminal")
    except CodexAppServerResponseError as error:
        if not _unloaded(error, thread):
            raise


async def _stop_terminals(worker: CodexWorker, scope: StopTurn) -> None:
    try:
        terminals = await background_terminals(worker.client, scope.thread)
    except CodexAppServerResponseError as error:
        if _unloaded(error, scope.thread):
            return
        raise
    failure: Exception | None = None
    if scope.partial_history or any(
        item not in scope.commands and proc not in scope.legacy_processes
        for proc, item in terminals.items()
    ):
        # Reopen can miss a live item. Some child streams omit thread/started,
        # so their history mode must come from the native thread metadata.
        try:
            if worker._history_mode(scope.thread) is None:
                await worker._child_info(scope.thread)
            legacy = worker._history_mode(scope.thread) == "legacy"
            async for _, item, _ in worker._history_items(scope.thread, scope.turn):
                worker._stop_lineage.item(worker, scope, item, legacy=legacy)
        except Exception as error:
            failure = error
    targets = []
    for process, item_id in terminals.items():
        if item_id in scope.commands or process in scope.legacy_processes:
            targets.append(_terminate(worker, scope.thread, process, item_id))
        elif scope.partial_history or scope.unknown_legacy_command:
            failure = ProtocolDefect("Codex did not identify the turn owning a live terminal")
    for result in await asyncio.gather(*targets, return_exceptions=True):
        if isinstance(result, BaseException):
            raise result
    if failure is not None:
        raise failure


async def _recover_spawn(worker: CodexWorker, parent: StopTurn, child: str) -> None:
    # Some Codex spawn modes announce only the receiver on the parent's stream.
    # Verify its native ancestry and its one turn before claiming any command.
    await worker._child_info(child)
    if worker.client.children.get(child) != parent.thread:
        raise ProtocolDefect("Codex did not confirm the spawned thread's parent")
    page = await worker.client.request(
        "thread/turns/list",
        {"threadId": child, "itemsView": "notLoaded", "sortDirection": "asc", "limit": 2},
    )
    if (
        not isinstance(page, dict)
        or not isinstance(turns := page.get("data"), list)
        or len(turns) != 1
        or page.get("nextCursor") is not None
    ):
        raise ProtocolDefect("Codex did not identify one turn for the new child")
    native = turns[0]
    if (
        not isinstance(native, dict)
        or not isinstance(turn_id := native.get("id"), str)
        or not turn_id
    ):
        raise ProtocolDefect("Codex omitted the spawned turn identity")
    marker = native.get("rootTurnId")
    if worker._stop_lineage.owners.get(child) != (parent.thread, parent.turn) or (
        marker is not None and marker not in (parent.turn, parent.native_root, turn_id)
    ):
        raise ProtocolDefect("Codex did not bind the spawned turn to this parent turn")
    key = (child, turn_id)
    status = native.get("status")
    if status == "inProgress":
        worker._event("turn/started", {"threadId": child, "turn": native})
        active = worker._active.get(turn_id)
        if active is None or active.thread != child:
            raise ProtocolDefect("Codex returned a conflicting spawned turn")
        scope = active.scope
    elif status in ("completed", "interrupted", "failed"):
        scope = worker._stop_lineage.turns.get(key) or StopTurn(child, turn_id)
    else:
        raise ProtocolDefect("Codex did not report the spawned turn's state")
    scope.partial_history = True
    worker._stop_lineage.turns[key] = scope
    parent.children[key] = scope
    parent.awaiting.discard(child)
    worker._stop_lineage.births.pop(child, None)


async def _contain_turn(worker: CodexWorker, scope: StopTurn, interrupt: bool) -> None:
    active = worker._active.get(scope.turn)
    if active is not None and active.scope is scope and interrupt:
        try:
            await worker.client.request(
                "turn/interrupt",
                {"threadId": scope.thread, "turnId": active.review_delegate or scope.turn},
            )
        except CodexAppServerResponseError as error:
            if error.code not in (-32600, -32602):
                raise
    else:
        active = None
    # Send command stops before waiting for a turn which may itself be
    # waiting for a shell or child. One refusal cannot strand its siblings.
    failure = None
    try:
        await _stop_terminals(worker, scope)
    except Exception as error:
        failure = error
    results = await asyncio.gather(
        *(_recover_spawn(worker, scope, child) for child in tuple(scope.awaiting)),
        return_exceptions=True,
    )
    for result in results:
        if isinstance(result, BaseException):
            raise result
    if failure:
        raise failure
    if active is None:
        return
    if not active.done.done():
        current = await worker._turn_info(active.thread, active.id)
        if current and current.get("status") in ("completed", "failed", "interrupted"):
            return
        await asyncio.shield(active.done)
    if active.done.result().state not in ("answered", "failed", "interrupted"):
        raise ProtocolDefect("Codex did not confirm the descendant turn ended")


def _subtree(root: StopTurn) -> set[StopTurn]:
    pending, found = [root], set()
    while pending:
        node = pending.pop()
        if node not in found:
            found.add(node)
            pending.extend(node.children.values())
    return found


async def contain(
    worker: CodexWorker, root: StopTurn, *, interrupt: bool = False, final: bool = True
) -> None:
    visited: set[StopTurn] = set()
    failure: BaseException | None = None
    try:
        async with asyncio.timeout(10):
            while batch := _subtree(root) - visited:
                results = await asyncio.gather(
                    *(_contain_turn(worker, node, interrupt or node is not root) for node in batch),
                    return_exceptions=True,
                )
                for result in results:
                    if isinstance(result, BaseException):
                        failure = result
                visited.update(batch)
            if failure is not None:
                raise failure
    finally:
        if final:
            for node in _subtree(root):
                node.stopped = True
                worker._stop_lineage.stopped[node.thread] = node
