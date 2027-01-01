from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_caller_tool import HostedAgentCallerTool
    from ..models.hosted_agent_capability_budgets import HostedAgentCapabilityBudgets
    from ..models.hosted_agent_capability_tool import HostedAgentCapabilityTool
    from ..models.hosted_agent_tool_limit import HostedAgentToolLimit
    from ..models.hosted_agent_tool_rule import HostedAgentToolRule


T = TypeVar("T", bound="HostedAgentCapabilityPolicy")


@_attrs_define
class HostedAgentCapabilityPolicy:
    """Which tools a version's runs may call, and when a person must approve a call."""

    tools: list[HostedAgentCapabilityTool] | Unset = UNSET
    budgets: HostedAgentCapabilityBudgets | Unset = UNSET
    """Limits on a run's tool calls. Without one, the plan's limit applies."""
    sensitive: list[str] | Unset = UNSET
    taint_mode: str | Unset = UNSET
    web: Any | Unset = UNSET
    caller_tools: list[HostedAgentCallerTool] | Unset = UNSET
    rules: list[HostedAgentToolRule] | Unset = UNSET
    limits: list[HostedAgentToolLimit] | Unset = UNSET
    unattended: bool | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tools: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.tools, Unset):
            tools = []
            for tools_item_data in self.tools:
                tools_item = tools_item_data.to_dict()
                tools.append(tools_item)

        budgets: dict[str, Any] | Unset = UNSET
        if not isinstance(self.budgets, Unset):
            budgets = self.budgets.to_dict()

        sensitive: list[str] | Unset = UNSET
        if not isinstance(self.sensitive, Unset):
            sensitive = self.sensitive

        taint_mode = self.taint_mode

        web = self.web

        caller_tools: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.caller_tools, Unset):
            caller_tools = []
            for caller_tools_item_data in self.caller_tools:
                caller_tools_item = caller_tools_item_data.to_dict()
                caller_tools.append(caller_tools_item)

        rules: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.rules, Unset):
            rules = []
            for rules_item_data in self.rules:
                rules_item = rules_item_data.to_dict()
                rules.append(rules_item)

        limits: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.limits, Unset):
            limits = []
            for limits_item_data in self.limits:
                limits_item = limits_item_data.to_dict()
                limits.append(limits_item)

        unattended = self.unattended

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if tools is not UNSET:
            field_dict["tools"] = tools
        if budgets is not UNSET:
            field_dict["budgets"] = budgets
        if sensitive is not UNSET:
            field_dict["sensitive"] = sensitive
        if taint_mode is not UNSET:
            field_dict["taint_mode"] = taint_mode
        if web is not UNSET:
            field_dict["web"] = web
        if caller_tools is not UNSET:
            field_dict["caller_tools"] = caller_tools
        if rules is not UNSET:
            field_dict["rules"] = rules
        if limits is not UNSET:
            field_dict["limits"] = limits
        if unattended is not UNSET:
            field_dict["unattended"] = unattended

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_caller_tool import HostedAgentCallerTool
        from ..models.hosted_agent_capability_budgets import HostedAgentCapabilityBudgets
        from ..models.hosted_agent_capability_tool import HostedAgentCapabilityTool
        from ..models.hosted_agent_tool_limit import HostedAgentToolLimit
        from ..models.hosted_agent_tool_rule import HostedAgentToolRule

        d = dict(src_dict)
        _tools = d.pop("tools", UNSET)
        tools: list[HostedAgentCapabilityTool] | Unset = UNSET
        if _tools is not UNSET:
            tools = []
            for tools_item_data in _tools:
                tools_item = HostedAgentCapabilityTool.from_dict(tools_item_data)

                tools.append(tools_item)

        _budgets = d.pop("budgets", UNSET)
        budgets: HostedAgentCapabilityBudgets | Unset
        if isinstance(_budgets, Unset):
            budgets = UNSET
        else:
            budgets = HostedAgentCapabilityBudgets.from_dict(_budgets)

        sensitive = cast(list[str], d.pop("sensitive", UNSET))

        taint_mode = d.pop("taint_mode", UNSET)

        web = d.pop("web", UNSET)

        _caller_tools = d.pop("caller_tools", UNSET)
        caller_tools: list[HostedAgentCallerTool] | Unset = UNSET
        if _caller_tools is not UNSET:
            caller_tools = []
            for caller_tools_item_data in _caller_tools:
                caller_tools_item = HostedAgentCallerTool.from_dict(caller_tools_item_data)

                caller_tools.append(caller_tools_item)

        _rules = d.pop("rules", UNSET)
        rules: list[HostedAgentToolRule] | Unset = UNSET
        if _rules is not UNSET:
            rules = []
            for rules_item_data in _rules:
                rules_item = HostedAgentToolRule.from_dict(rules_item_data)

                rules.append(rules_item)

        _limits = d.pop("limits", UNSET)
        limits: list[HostedAgentToolLimit] | Unset = UNSET
        if _limits is not UNSET:
            limits = []
            for limits_item_data in _limits:
                limits_item = HostedAgentToolLimit.from_dict(limits_item_data)

                limits.append(limits_item)

        unattended = d.pop("unattended", UNSET)

        hosted_agent_capability_policy = cls(
            tools=tools,
            budgets=budgets,
            sensitive=sensitive,
            taint_mode=taint_mode,
            web=web,
            caller_tools=caller_tools,
            rules=rules,
            limits=limits,
            unattended=unattended,
        )

        hosted_agent_capability_policy.additional_properties = d
        return hosted_agent_capability_policy

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
