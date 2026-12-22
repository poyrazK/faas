from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_period_segment_counts import InsightFunnelPeriodSegmentCounts
    from ..models.insight_funnel_segment_filter import InsightFunnelSegmentFilter
    from ..models.insight_funnel_segment_impact import InsightFunnelSegmentImpact


T = TypeVar("T", bound="InsightFunnelPeriodSegment")


@_attrs_define
class InsightFunnelPeriodSegment:
    """Insight funnel period segment."""

    filter_: InsightFunnelSegmentFilter
    """Selects the returned segment using the same property on the matched funnel entry event."""
    current: InsightFunnelPeriodSegmentCounts
    """Insight funnel period segment counts."""
    previous: InsightFunnelPeriodSegmentCounts
    """Insight funnel period segment counts."""
    impact: InsightFunnelSegmentImpact | Unset = UNSET
    """Conversion contribution and its two effects as fractions, available with complete data and entrants in both
    periods."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        filter_ = self.filter_.to_dict()

        current = self.current.to_dict()

        previous = self.previous.to_dict()

        impact: dict[str, Any] | Unset = UNSET
        if not isinstance(self.impact, Unset):
            impact = self.impact.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "filter": filter_,
                "current": current,
                "previous": previous,
            }
        )
        if impact is not UNSET:
            field_dict["impact"] = impact

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_period_segment_counts import InsightFunnelPeriodSegmentCounts
        from ..models.insight_funnel_segment_filter import InsightFunnelSegmentFilter
        from ..models.insight_funnel_segment_impact import InsightFunnelSegmentImpact

        d = dict(src_dict)
        filter_ = InsightFunnelSegmentFilter.from_dict(d.pop("filter"))

        current = InsightFunnelPeriodSegmentCounts.from_dict(d.pop("current"))

        previous = InsightFunnelPeriodSegmentCounts.from_dict(d.pop("previous"))

        _impact = d.pop("impact", UNSET)
        impact: InsightFunnelSegmentImpact | Unset
        if isinstance(_impact, Unset):
            impact = UNSET
        else:
            impact = InsightFunnelSegmentImpact.from_dict(_impact)

        insight_funnel_period_segment = cls(
            filter_=filter_,
            current=current,
            previous=previous,
            impact=impact,
        )

        insight_funnel_period_segment.additional_properties = d
        return insight_funnel_period_segment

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
