from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_tool_condition import HostedAgentToolCondition


T = TypeVar("T", bound="HostedAgentToolRule")


@_attrs_define
class HostedAgentToolRule:
    """Changes the mode of a tool's calls whose arguments meet every condition."""

    tool: str
    when: list[HostedAgentToolCondition]
    mode: str
    reason: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tool = self.tool

        when = []
        for when_item_data in self.when:
            when_item = when_item_data.to_dict()
            when.append(when_item)

        mode = self.mode

        reason = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "tool": tool,
                "when": when,
                "mode": mode,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_tool_condition import HostedAgentToolCondition

        d = dict(src_dict)
        tool = d.pop("tool")

        when = []
        _when = d.pop("when")
        for when_item_data in _when:
            when_item = HostedAgentToolCondition.from_dict(when_item_data)

            when.append(when_item)

        mode = d.pop("mode")

        reason = d.pop("reason", UNSET)

        hosted_agent_tool_rule = cls(
            tool=tool,
            when=when,
            mode=mode,
            reason=reason,
        )

        hosted_agent_tool_rule.additional_properties = d
        return hosted_agent_tool_rule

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
