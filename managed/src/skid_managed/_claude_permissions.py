"""Offer the allow rules Claude can install for the life of its native session."""

import json
import re
from collections.abc import Awaitable, Callable
from typing import Any

from claude_agent_sdk.types import PermissionRuleValue, PermissionUpdate


class _SessionAllow(PermissionUpdate):
    def to_dict(self) -> dict[str, Any]:
        # SDK 0.2.130 emits ruleContent: null for whole-tool rules. Claude
        # silently drops that update. The native protocol requires an absent key.
        update = super().to_dict()
        for rule in update["rules"]:
            if rule["ruleContent"] is None:
                del rule["ruleContent"]
        return update


async def session_choices(
    name: str,
    suggestions: list[PermissionUpdate],
    may_offer_whole_tool: bool,
    query: Callable[[dict[str, str]], Awaitable[dict[str, Any]]],
) -> dict[str, list[PermissionUpdate]]:
    if not re.fullmatch(r"[A-Za-z0-9_-]+", name):
        return {}

    rulesets = [
        item.rules
        for item in suggestions
        if item.type == "addRules"
        and item.behavior == "allow"
        and item.rules
        and all(rule.tool_name == name for rule in item.rules)
    ]
    if not suggestions and may_offer_whole_tool:
        # The same-request managed_rules_only flag is absent without a suggested
        # addRules. Check current policy before constructing a whole-tool rule.
        try:
            settings = (await query({"subtype": "get_settings"})).get("effective")
        except Exception:
            return {}
        if isinstance(settings, dict) and not settings.get("allowManagedPermissionRulesOnly"):
            rulesets.append([PermissionRuleValue(name)])

    calls = "shell commands" if name == "Bash" else f"{name} calls"
    choices = {}
    for rules in rulesets:
        if any(rule.rule_content is None for rule in rules):
            reach = f"all {calls}"
        else:
            patterns = " or ".join(json.dumps(rule.rule_content) for rule in rules)
            reach = f"{calls} matching {patterns}"
        choices[f"allow {reach} in this session and its agents"] = [
            _SessionAllow(type="addRules", rules=rules, behavior="allow", destination="session")
        ]
    return choices
