from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.outbound_ai_usage_estimate_reason import (
    OutboundAIUsageEstimateReason,
    check_outbound_ai_usage_estimate_reason,
)

T = TypeVar("T", bound="OutboundAIUsageEstimate")


@_attrs_define
class OutboundAIUsageEstimate:
    """Calls of one rollup estimated for the same reason."""

    reason: OutboundAIUsageEstimateReason
    """received_text: the answer was cut, and counts at the text that arrived. run_time: a Claude answer was cut
    while it hid output such as thinking, and counts at how long it ran. no_answer: the provider never answered, and
    the call counts at the most it could have used. reserved_maximum: the answer does not show what was used, and
    the call counts at the most it could have used."""
    requests: int
    cost_millicents: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        reason: str = self.reason

        requests = self.requests

        cost_millicents = self.cost_millicents

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "reason": reason,
                "requests": requests,
                "cost_millicents": cost_millicents,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        reason = check_outbound_ai_usage_estimate_reason(d.pop("reason"))

        requests = d.pop("requests")

        cost_millicents = d.pop("cost_millicents")

        outbound_ai_usage_estimate = cls(
            reason=reason,
            requests=requests,
            cost_millicents=cost_millicents,
        )

        outbound_ai_usage_estimate.additional_properties = d
        return outbound_ai_usage_estimate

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
