from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_funnel_period_segment import InsightFunnelPeriodSegment
    from ..models.insight_funnel_segment_impact import InsightFunnelSegmentImpact


T = TypeVar("T", bound="InsightFunnelPeriodSegments")


@_attrs_define
class InsightFunnelPeriodSegments:
    """Insight funnel period segments."""

    property_: str
    rows: list[InsightFunnelPeriodSegment]
    impact: InsightFunnelSegmentImpact | Unset = UNSET
    """Conversion contribution and its two effects as fractions, available with complete data and entrants in both
    periods."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        property_ = self.property_

        rows = []
        for rows_item_data in self.rows:
            rows_item = rows_item_data.to_dict()
            rows.append(rows_item)

        impact: dict[str, Any] | Unset = UNSET
        if not isinstance(self.impact, Unset):
            impact = self.impact.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "property": property_,
                "rows": rows,
            }
        )
        if impact is not UNSET:
            field_dict["impact"] = impact

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_funnel_period_segment import InsightFunnelPeriodSegment
        from ..models.insight_funnel_segment_impact import InsightFunnelSegmentImpact

        d = dict(src_dict)
        property_ = d.pop("property")

        rows = []
        _rows = d.pop("rows")
        for rows_item_data in _rows:
            rows_item = InsightFunnelPeriodSegment.from_dict(rows_item_data)

            rows.append(rows_item)

        _impact = d.pop("impact", UNSET)
        impact: InsightFunnelSegmentImpact | Unset
        if isinstance(_impact, Unset):
            impact = UNSET
        else:
            impact = InsightFunnelSegmentImpact.from_dict(_impact)

        insight_funnel_period_segments = cls(
            property_=property_,
            rows=rows,
            impact=impact,
        )

        insight_funnel_period_segments.additional_properties = d
        return insight_funnel_period_segments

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
