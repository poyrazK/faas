from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_request import InsightFunnelRequest


T = TypeVar("T", bound="InsightFunnelPeriodRequest")


@_attrs_define
class InsightFunnelPeriodRequest:
    """Insight funnel period request."""

    funnel: InsightFunnelRequest
    """A funnel query."""
    range_days: int
    """Requested entry days per period."""
    segment_property: str | Unset = UNSET
    """Optional event property on the matched entry event."""

    def to_dict(self) -> dict[str, Any]:
        funnel = self.funnel.to_dict()

        range_days = self.range_days

        segment_property = self.segment_property

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "funnel": funnel,
                "range_days": range_days,
            }
        )
        if segment_property is not UNSET:
            field_dict["segment_property"] = segment_property

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_request import InsightFunnelRequest

        d = dict(src_dict)
        funnel = InsightFunnelRequest.from_dict(d.pop("funnel"))

        range_days = d.pop("range_days")

        segment_property = d.pop("segment_property", UNSET)

        insight_funnel_period_request = cls(
            funnel=funnel,
            range_days=range_days,
            segment_property=segment_property,
        )

        return insight_funnel_period_request
