"""App-scoped worktree requests. The host verifies each native call before transferring its writer."""

from __future__ import annotations

import json
from hashlib import sha256
from pathlib import Path
from typing import TYPE_CHECKING, Any
from uuid import NAMESPACE_URL, UUID, uuid5

from . import _app_lifecycle, _worktrees
from ._worker_review import replace_file

if TYPE_CHECKING:
    from .worker import Worker

HANDOFF = "t3_worktree_handoff"
STATUS = "t3_worktree_status"


# ECMAScript WhiteSpace and LineTerminator, used by the pinned trimmed string schema.
def trim_continuation(text: str) -> str:
    return text.strip(
        "\t\n\v\f\r \u00a0\u1680\u2000\u2001\u2002\u2003\u2004"
        "\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000\ufeff"
    )


def valid_continuation(text: str) -> bool:
    try:
        return bool(text) and "\0" not in text and len(text.encode("utf-16-le")) <= 2 * 120_000
    except UnicodeEncodeError:
        return False


def request_result(directory, ident, row, provider):
    try:
        if not isinstance(ident, str) or str(UUID(ident)) != ident:
            return None
        settled = directory / "settled"
        try:
            petition = json.loads((directory / f"{ident}.json").read_bytes())
        except FileNotFoundError:
            petition = json.loads((settled / f"{ident}.json").read_bytes())
        if (petition["id"], petition["thread"], petition["account"], petition["provider"]) != (
            ident,
            row["thread"],
            row["account"],
            provider,
        ):
            return None
        try:
            outcome = json.loads((settled / f"{ident}.receipt").read_bytes())
        except FileNotFoundError:
            outcome = {"state": "submitted"}
        continuation = outcome.get("continuation")
        if isinstance(continuation, dict) and continuation.get("status") == "pending":
            path = directory.parent / "worktree-continuations" / f"{ident}.receipt"
            try:
                outcome["continuation"] = json.loads(path.read_bytes())
            except FileNotFoundError:
                pass
        return {"id": ident, **outcome}
    except (FileNotFoundError, KeyError, ValueError):
        return None


def submit(
    worker: Worker,
    socket_name: str,
    petitions: dict[str, str],
    op: str,
    args: dict[str, Any],
    root: str,
    call: str,
) -> dict[str, Any]:
    provider = worker.provider
    native = provider.thread_id
    history = worker.conversation.history
    assert history is not None
    row = worker.conversation.row
    cwd = provider.review_workspace
    if not cwd or row["cwd"] != cwd or history.native != native:
        return {"error": "The conversation's working directory or native writer changed."}
    attached = _worktrees.attachment(worker.results, row["thread"], Path(cwd))
    directory = worker.results / "worktree-requests"
    if op == STATUS:
        result = {
            "attached": attached is not None,
            "defaultStartFromOrigin": True,
            "worktreePath": None,
            "branch": None,
            "projectWorkspaceRoot": cwd,
            **(attached or {}),
        }
        attached_id = result.pop("launchId", None)
        explicit = "requestId" in args
        ident = args.get("requestId") if explicit else next(reversed(petitions), attached_id)
        if args.keys() - {"requestId"}:
            return {"error": "Invalid worktree request."}
        if ident or explicit:
            outcome = request_result(directory, ident, row, provider.attachment_provider)
            if outcome:
                result["lastRequest"] = outcome
            elif explicit:
                return {"error": "No such worktree request in this conversation and account."}
        return result
    if attached:
        return {"error": "This conversation already has a worktree."}
    if _app_lifecycle.status(history.db)["state"] == "settled":
        return {"error": "Reopen this settled conversation before moving it."}
    if not isinstance(args.get("branch"), str) or args.keys() - {
        "branch",
        "baseRef",
        "startFromOrigin",
        "runSetupScript",
        "continuationPrompt",
    }:
        return {"error": "Invalid worktree selection."}
    args = dict(args)
    for field in ("branch", "baseRef"):
        if field in args:
            ref = args[field]
            if (
                not isinstance(ref, str)
                or not (ref := ref.strip(" \t\r\n\f\v"))
                or len(ref) > 4096
                or "\x00" in ref
            ):
                return {"error": "Select a nonempty git ref."}
            args[field] = ref
    if any(type(args[k]) is not bool for k in ("startFromOrigin", "runSetupScript") if k in args):
        return {"error": "Invalid worktree option."}
    if "continuationPrompt" in args:
        prompt = args["continuationPrompt"]
        if (
            not isinstance(prompt, str)
            or not valid_continuation(prompt := trim_continuation(prompt))
        ):
            return {"error": "Enter a continuation prompt of at most 120000 UTF-16 code units."}
        args["continuationPrompt"] = prompt
    thread, epoch = row["thread"], worker.editor.epoch
    identity = json.dumps([row["environment"], thread, row["account"], native, root, call])
    ident = str(uuid5(NAMESPACE_URL, "skid:worktree:" + identity))
    petition = {
        "id": ident,
        "thread": thread,
        "epoch": epoch,
        "root": root,
        "socket": socket_name,
        "provider": provider.attachment_provider,
        "account": row["account"],
        "profile": row["profile"],
        "cwd": cwd,
        **args,
    }
    data = json.dumps(petition, sort_keys=True, ensure_ascii=False).encode()
    digest = sha256(data).hexdigest()
    directory.mkdir(mode=0o700, exist_ok=True)
    path = directory / f"{ident}.json"
    # The host moves the same immutable file into settled/ after deciding.
    # Keep the in-process digest as a separate witness for the host.
    receipt = {
        "state": "submitted",
        "id": ident,
        "note": "End this turn. The host verifies the move before opening the next writer.",
    }
    if ident in petitions:
        if petitions[ident] == digest:
            return receipt
        return {"error": "This call already names another worktree selection."}
    if path.exists() or (directory / "settled" / path.name).exists():
        return {"error": "This worktree call belongs to a previous writer."}
    if any((directory / f"{key}.json").exists() for key in petitions):
        return {"error": "A worktree handoff is already pending for this thread."}
    replace_file(path, data)
    petitions[ident] = digest
    return receipt
