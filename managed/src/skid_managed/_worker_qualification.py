"""Match reviewed managed operations against their native execution contract."""

from __future__ import annotations

import hashlib
import json
import os
import re
from argparse import Namespace
from collections.abc import Iterator, Mapping
from dataclasses import dataclass
from functools import cache
from importlib.metadata import version
from importlib.resources import files
from pathlib import Path
from typing import Protocol, TypeGuard

from ._action_forms import WORKFLOW_START_GRANTS
from ._claude_diagnostics import SESSION_DIAGNOSTICS
from ._input_attachments import ANTIGRAVITY_IMAGE, CLAUDE_TYPES, IMAGE_TYPES, attachment_grant

_REGISTRY = "_worker_qualification.json"
# Change a revision when the adapter's qualified launch or effect contract changes.
_ACCOUNT_ENV = {"codex": "CODEX_HOME", "claude": "CLAUDE_CONFIG_DIR"}
_LAUNCH_KEYS = {
    "codex": {"model", "effort", "approval_policy", "sandbox"},
    "claude": {"model", "effort", "permission_mode"},
}
_EFFECTIVE_KEYS = {
    "codex": _LAUNCH_KEYS["codex"]
    | {"model_provider", "goals", "wake_on_agent_messages", "in_app_local_automation"},
    "claude": _LAUNCH_KEYS["claude"] | {"model_provider"},
}
_OPTIONAL_EFFECTIVE_KEYS = {
    "codex": {
        "approvals_reviewer",
        "default_mode_request_user_input",
        "history_mode",
        "permission_profile",
        "service_tier",
    }
}
_NATIVE_MAGIC = {
    b"\x7fELF",
    b"\xfe\xed\xfa\xce",
    b"\xce\xfa\xed\xfe",
    b"\xfe\xed\xfa\xcf",
    b"\xcf\xfa\xed\xfe",
    b"\xca\xfe\xba\xbe",
    b"\xbe\xba\xfe\xca",
    b"\xca\xfe\xba\xbf",
    b"\xbf\xba\xfe\xca",
}
_SHA256 = re.compile(r"[a-f0-9]{64}\Z")
_OPERATION = re.compile(r"[a-z][a-z0-9_.-]*\Z")
# The application server owns each pending callback. Its actual request supplies
# the form, permission choices and optional turn; unrelated approvals cannot use these grants.
_CODEX_TOOL_ANSWERS = frozenset(
    f"request.answer.{family}.{scope}{effect}"
    for scope in ("root", "child", "root-thread", "child-thread")
    for family in ("mcp-form", "mcp-confirm", "mcp-permission")
    for effect in (("",) if family == "mcp-form" else ("", ".session", ".always"))
)
_PRECONTACT_OPERATIONS = {
    "session.start",
    "session.add_dirs",
    "resume",
    "thread.restore",
}
CODEX_ACCOUNT_OPERATIONS = frozenset(
    {
        "thread.pin",
        "thread.unpin",
        "thread.read",
        "thread.delete_archived",
    }
)
ACCOUNT_OPERATIONS = {
    "codex": CODEX_ACCOUNT_OPERATIONS, "claude": frozenset({"workspace.trust"}), "antigravity": frozenset(),
}
# These named controls run only after the selected worker connects. The daemon
# validates its owner; the memory dialog rechecks the current policy and source.
_LIVE_LOCAL_OPERATIONS = {
    "codex": {"codex.daemon.start", "codex.daemon.stop", "codex.daemon.restart"},
    "claude": {
        "claude.daemon.start",
        "claude.daemon.stop_keep_workers",
        "claude.daemon.stop_with_workers",
        "claude.memory.inspect",
        "claude.memory.set",
        "claude.memory.open",
    },
}
Profile = Mapping[str, object]


@dataclass(frozen=True)
class AntigravityQualification:
    """The selected executable and the account policy for this launch."""

    account: str | None
    executable_sha256: str
    tier: str | None

    @classmethod
    def for_launch(cls, executable: Path, account: str | None, active: bool) -> AntigravityQualification | None:
        digest = _native_digest(executable)
        if digest is None:
            return None
        if active:
            return cls(None, digest, None) if account is None else None
        if not account or not _SHA256.fullmatch(account):
            return None
        registry = json.loads(files(__package__).joinpath(_REGISTRY).read_bytes())
        for row in registry["antigravity_subscribers"]:
            if row["account"] == account and _SHA256.fullmatch(row["receipt"]) and row["tier"]:
                return cls(account, digest, row["tier"])
        return None

    def operations(self, effective: Profile | None = None) -> frozenset[str]:
        operations = frozenset({"session.start", "resume"})
        if effective and effective.get("model_provider") == "oauth-personal":
            operations |= {"send", "request.answer"}
            if self.account is None:
                if effective.get("image_input") is True:
                    operations |= {attachment_grant("send", ANTIGRAVITY_IMAGE)}
                if effective.get("session_close") is True:
                    operations |= {"session.retire"}
        return operations


class QualificationCheck(Protocol):
    def __call__(self, effective: Profile | None = None) -> frozenset[str]: ...


def _native_digest(path: Path) -> str | None:
    if not path.is_file() or not os.access(path, os.X_OK):
        return None
    with path.open("rb") as stream:
        if stream.read(4) not in _NATIVE_MAGIC:
            return None
        stream.seek(0)
        return hashlib.file_digest(stream, "sha256").hexdigest()


def _profile(values: object, keys: set[str]) -> TypeGuard[dict[str, str]]:
    return (
        isinstance(values, dict)
        and values.keys() <= keys
        and all(isinstance(value, str) and value for value in values.values())
    )


def _launch_profile(values: object, keys: set[str]) -> TypeGuard[dict[str, str | None]]:
    return (
        isinstance(values, dict)
        and values.keys() <= keys
        and all(value is None or isinstance(value, str) and value for value in values.values())
    )


def _verified_grants(
    executable: Path, provider: str
) -> Iterator[tuple[str, Mapping[str, str | None], dict[str, str]]]:
    # The selector belongs to historical evidence for additional operations.
    # It has no role in ordinary native starts, thread identity or account auth.
    home = Path.home()
    account = Path(os.environ.get(_ACCOUNT_ENV[provider], str(home / ("." + provider))))
    if (
        not account.is_absolute()
        or account.parent != home
        or account.is_symlink()
        or not account.is_dir()
    ):
        return
    selector = hashlib.sha256(f"skid:native-profile:{provider}:{account.name}".encode()).hexdigest()
    registry = json.loads(files(__package__).joinpath(_REGISTRY).read_bytes())
    if registry["version"] != 3:
        raise ValueError("unsupported Skid native qualification registry")
    profiles = [
        (index, p)
        for index, p in enumerate(registry["profiles"])
        if p["provider"] == provider and p["selector_sha256"] == selector
    ]
    if not profiles:
        return
    native = _native_digest(executable)
    sdk = version("claude-agent-sdk") if provider == "claude" else None
    selected = {
        i for i, p in profiles if p["executable_sha256"] == native and p["sdk_version"] == sdk
    }
    required = _EFFECTIVE_KEYS[provider]
    supported = required | _OPTIONAL_EFFECTIVE_KEYS.get(provider, set())
    for row in registry["contracts"]:
        if row["profile"] not in selected:
            continue
        launch_values = row["launch"]
        effective_values = row["effective"]
        if not _launch_profile(launch_values, _LAUNCH_KEYS[provider]) or not _profile(
            effective_values, supported
        ):
            raise ValueError("invalid Skid native qualification settings")
        operations = (
            op
            for digest, group in row["receipts"].items()
            if _SHA256.fullmatch(digest)
            for op in group
        )
        for operation in operations:
            if not _OPERATION.fullmatch(operation):
                continue
            if operation == "workflow.start" or (
                provider != "claude"
                and (
                    operation in WORKFLOW_START_GRANTS.values()
                    or operation in ("workflow.stop", "workflow.stop.child", "workflow.save")
                )
            ):
                continue
            if provider == "codex":
                if (
                    operation in ("send", "steer", "queue", "queue.recall")
                    or operation.startswith("input.")
                ) and effective_values.get("history_mode") not in ("legacy", "paginated"):
                    continue
            if operation in _LIVE_LOCAL_OPERATIONS[provider]:
                if launch_values != {} or effective_values:
                    continue
            elif any(operation in names for names in ACCOUNT_OPERATIONS.values()):
                # These operations run against a saved account. They never start
                # or resume a thread and have no model settings.
                if (
                    operation not in ACCOUNT_OPERATIONS[provider]
                    or launch_values != {}
                    or effective_values != {}
                ):
                    continue
            elif operation in _PRECONTACT_OPERATIONS:
                if launch_values.keys() != _LAUNCH_KEYS[provider] or effective_values:
                    continue
            elif not required <= effective_values.keys():
                continue
            yield operation, launch_values, effective_values


CLAUDE_ENDPOINT_KEY = "ANTHROPIC_BASE_URL"
CLAUDE_ENROLLED_ENDPOINT = "https://api.anthropic.com"
_EXPLICIT_AUTH_ENV = (
    "ANTHROPIC_API_KEY",
    "ANTHROPIC_AUTH_TOKEN",
    "ANTHROPIC_PROFILE",
    "ANTHROPIC_FEDERATION_RULE_ID",
    "CLAUDE_CODE_OAUTH_TOKEN",
)
_PROVIDER_FLAGS = (
    "CLAUDE_CODE_USE_BEDROCK",
    "CLAUDE_CODE_USE_VERTEX",
    "CLAUDE_CODE_USE_FOUNDRY",
    "CLAUDE_CODE_USE_MANTLE",
    "CLAUDE_CODE_USE_GOOGLE_CLOUD",
)
_ROUTE_HEADERS = {"authorization", "x-api-key", "host", "anthropic-organization-id"}


def enrolled_claude_inference_route(settings: object) -> bool:
    if not isinstance(settings, dict) or settings.get("apiKeyHelper"):
        return False
    env = settings.get("env", {})
    if not isinstance(env, dict):
        return False
    # Native applies a configured endpoint over the inherited one.
    endpoint = env.get(CLAUDE_ENDPOINT_KEY)
    if endpoint is None or endpoint == "":
        endpoint = os.environ.get(CLAUDE_ENDPOINT_KEY, "")
    if endpoint not in ("", CLAUDE_ENROLLED_ENDPOINT, CLAUDE_ENROLLED_ENDPOINT + "/"):
        return False
    # Auth inputs have their own precedence; avoid recording any value.
    for values in (os.environ, env):
        if any(values.get(key) for key in _EXPLICIT_AUTH_ENV):
            return False
        if any(
            str(values.get(key, "")).lower() in ("1", "true", "yes", "on")
            for key in _PROVIDER_FLAGS
        ):
            return False
        headers = values.get("ANTHROPIC_CUSTOM_HEADERS", "")
        if not isinstance(headers, str) or any(
            line.partition(":")[0].strip().lower() in _ROUTE_HEADERS
            for line in headers.splitlines()
        ):
            return False
    return True


def claude_requires_inference_route(operation: str) -> bool:
    # An enrolled inference witness covers the default endpoint and account
    # auth. Native local effects have their own witnesses and keep their grants.
    return (
        operation
        in {
            "send",
            "steer",
            "queue",
            "compact",
            "side_question",
            "goal.set",
            "project.init",
            "claude.recap",
            "claude.fast.set",
            "claude.usage.inspect",
            "claude.loop.run",
            "claude.schedule.start",
            *SESSION_DIAGNOSTICS,
            "workflow.start",
        }
        or operation.startswith(("input.", "workflow.start."))
        or (
            operation.startswith("request.answer.")
            and (operation.endswith(".note") or operation.startswith("request.answer.question."))
        )
    )


def qualification_checker(
    executable: Path, provider: str, options: Namespace, *, account_operations: bool = False
) -> QualificationCheck:
    """Launch from the enrolled program. Read optional operation evidence on demand."""
    # Starting or reopening the chosen native program is a basic session action.
    # Native open still checks its selected account, workspace and actual thread.
    if provider == "antigravity":
        qualification = AntigravityQualification.for_launch(executable, options.agy_account, options.agy_active)
        return qualification.operations if qualification else lambda effective=None: frozenset()
    if provider not in _ACCOUNT_ENV:
        return lambda effective=None: frozenset()
    home = Path.home()
    selected = Path(os.environ.get(_ACCOUNT_ENV[provider], str(home / ("." + provider))))
    basic = frozenset()
    if (
        executable.is_absolute()
        and executable.is_file()
        and os.access(executable, os.X_OK)
        and selected.is_absolute()
        and selected.is_dir()
    ):
        basic = frozenset({"session.start", "resume", "session.add_dirs"})
        if provider == "codex":
            basic |= {"thread.restore"}
        if provider == "claude":
            basic |= {"workspace.trust"}
    launch = vars(options)

    @cache
    def candidates() -> list[tuple[str, dict[str, str]]]:
        return [
            (operation, effective_values)
            for operation, launch_values, effective_values in _verified_grants(executable, provider)
            if all(
                launch.get(key) == value or launch.get(key) is None and key in effective_values
                for key, value in launch_values.items()
            )
        ]

    def check(effective: Profile | None = None) -> frozenset[str]:
        if effective is None and not account_operations:
            return basic
        settings = effective if effective is not None else {}
        # Once the native handshake has established its current settings, the
        # transport proves each actual input and its receiving turn separately.
        operations = basic
        if (
            basic
            and isinstance(settings.get("model"), str)
            and (
                provider == "codex"
                and settings.get("history_mode") in ("legacy", "paginated")
                and settings.get("approval_policy")
                and settings.get("sandbox")
                or provider == "claude"
                and settings.get("permission_mode")
            )
        ):
            operations |= {"send", "steer", "queue", "work.stop"}
            # The adapter verifies native model support and exact bytes at dispatch.
            # Claude's native mid-turn message forwards images and drops documents.
            for mode in ("send", "steer", "queue"):
                media = CLAUDE_TYPES if provider == "claude" and mode != "steer" else IMAGE_TYPES
                operations |= {attachment_grant(mode, kind) for kind in media}
            if provider == "claude" and settings.get("session_policy_protocol") is True:
                operations |= {"settings.mode", "mode.set"}
            if provider == "codex" and settings.get("permission_profiles_readable") is True:
                operations |= {"settings.permissions"}
            if provider == "codex" and settings.get("collaboration_modes_readable") is True:
                operations |= {"settings.mode"}
            if settings.get("prompt_rewind") is True and (
                provider == "claude" or settings.get("history_mode") == "paginated"
            ):
                # Editing and conversation-only rewind use the same verified history cut.
                operations |= {"message.edit", "thread.rewind" if provider == "codex" else "rewind_conversation"}
            if settings.get("manual_compaction") is True:
                operations |= {"thread.compact" if provider == "codex" else "compact"}
            if provider == "codex":
                operations |= _CODEX_TOOL_ANSWERS
                if settings.get("mcp_oauth") is True:
                    operations |= {"codex.mcp.oauth.start", "codex.mcp.oauth.complete"}
                if settings.get("feedback_upload") is True:
                    operations |= {"feedback.upload"}
                if settings.get("default_mode_request_user_input") == "true":
                    operations |= {"request.answer.question-default.root", "request.answer.question-default.child"}
                if settings.get("goals") == "true" and settings.get("goal_readable") is True:
                    operations |= {"goal.inspect", "goal.set", "goal.clear"}
                operations |= {
                    "settings.update",
                    "thread.fork",
                    "request.answer.worktree-handoff.root",
                    "request.answer.pull-request-unlink.root",
                    "request.answer.command.root",
                    "request.answer.command.root.standing",
                    "request.answer.file.root",
                    "request.answer.file.root.standing",
                    "request.answer.question.root",
                    "request.answer.command.child",
                    "request.answer.file.child",
                    "request.answer.question.child",
                }
            else:
                if settings.get("goal_builtin") is True:
                    operations |= {"goal.set", "goal.inspect", "goal.clear"}
                if settings.get("mcp_oauth") is True:
                    operations |= {"claude.mcp.oauth.start", "claude.mcp.oauth.complete"}
                if settings.get("interrupt_receipts") is True:
                    operations |= {"session.interrupt"}
                operations |= {
                    "model.set",
                    "effort.set",
                    "fork_conversation",
                    "request.answer.bash.root",
                    "request.answer.bash.child",
                    "request.answer.bash.root.session",
                    "request.answer.bash.child.session",
                    "request.answer.tool.root",
                    "request.answer.tool.child",
                    "request.answer.tool.root.session",
                    "request.answer.tool.child.session",
                    "request.answer.question.root",
                    "request.answer.question.child",
                }
        return operations | frozenset(
            operation
            for operation, expected in candidates()
            if (effective is not None or operation not in _LIVE_LOCAL_OPERATIONS.get(provider, ()))
            and (
                provider != "claude"
                or not claude_requires_inference_route(operation)
                or settings.get("inference_route") == "enrolled"
            )
            and all(settings.get(key) == value for key, value in expected.items())
        )

    return check


def load_qualification(
    executable: Path,
    provider: str,
    options: Namespace,
    *,
    effective: Profile | None = None,
) -> frozenset[str]:
    """Return operation names supported by the exact launch and effective profile."""
    return qualification_checker(executable, provider, options, account_operations=True)(effective)
