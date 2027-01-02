from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.hosted_agent_tool_sum import HostedAgentToolSum


T = TypeVar("T", bound="HostedAgentToolLimit")


@_attrs_define
class HostedAgentToolLimit:
    """Bounds the calls of one tool in a run, or the sum of one of its number arguments."""

    tool: str
    calls: int | Unset = UNSET
    sum_: HostedAgentToolSum | Unset = UNSET
    """The number argument a tool limit adds up, and its maximum."""
    over: str | Unset = UNSET
    reason: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tool = self.tool

        calls = self.calls

        sum_: dict[str, Any] | Unset = UNSET
        if not isinstance(self.sum_, Unset):
            sum_ = self.sum_.to_dict()

        over = self.over

        reason = self.reason

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "tool": tool,
            }
        )
        if calls is not UNSET:
            field_dict["calls"] = calls
        if sum_ is not UNSET:
            field_dict["sum"] = sum_
        if over is not UNSET:
            field_dict["over"] = over
        if reason is not UNSET:
            field_dict["reason"] = reason

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.hosted_agent_tool_sum import HostedAgentToolSum

        d = dict(src_dict)
        tool = d.pop("tool")

        calls = d.pop("calls", UNSET)

        _sum_ = d.pop("sum", UNSET)
        sum_: HostedAgentToolSum | Unset
        if isinstance(_sum_, Unset):
            sum_ = UNSET
        else:
            sum_ = HostedAgentToolSum.from_dict(_sum_)

        over = d.pop("over", UNSET)

        reason = d.pop("reason", UNSET)

        hosted_agent_tool_limit = cls(
            tool=tool,
            calls=calls,
            sum_=sum_,
            over=over,
            reason=reason,
        )

        hosted_agent_tool_limit.additional_properties = d
        return hosted_agent_tool_limit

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
