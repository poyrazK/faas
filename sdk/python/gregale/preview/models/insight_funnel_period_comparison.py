from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel import InsightFunnel
    from ..models.insight_funnel_period_segments import InsightFunnelPeriodSegments


T = TypeVar("T", bound="InsightFunnelPeriodComparison")


@_attrs_define
class InsightFunnelPeriodComparison:
    """Insight funnel period comparison."""

    current: InsightFunnel
    """A funnel result with its optional live cohort comparison."""
    previous: InsightFunnel
    """A funnel result with its optional live cohort comparison."""
    range_days: int
    """Effective entry days per period after applying retention."""
    requested_range_days: int
    segments: InsightFunnelPeriodSegments | Unset = UNSET
    """Insight funnel period segments."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        current = self.current.to_dict()

        previous = self.previous.to_dict()

        range_days = self.range_days

        requested_range_days = self.requested_range_days

        segments: dict[str, Any] | Unset = UNSET
        if not isinstance(self.segments, Unset):
            segments = self.segments.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "current": current,
                "previous": previous,
                "range_days": range_days,
                "requested_range_days": requested_range_days,
            }
        )
        if segments is not UNSET:
            field_dict["segments"] = segments

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel import InsightFunnel
        from ..models.insight_funnel_period_segments import InsightFunnelPeriodSegments

        d = dict(src_dict)
        current = InsightFunnel.from_dict(d.pop("current"))

        previous = InsightFunnel.from_dict(d.pop("previous"))

        range_days = d.pop("range_days")

        requested_range_days = d.pop("requested_range_days")

        _segments = d.pop("segments", UNSET)
        segments: InsightFunnelPeriodSegments | Unset
        if isinstance(_segments, Unset):
            segments = UNSET
        else:
            segments = InsightFunnelPeriodSegments.from_dict(_segments)

        insight_funnel_period_comparison = cls(
            current=current,
            previous=previous,
            range_days=range_days,
            requested_range_days=requested_range_days,
            segments=segments,
        )

        insight_funnel_period_comparison.additional_properties = d
        return insight_funnel_period_comparison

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
