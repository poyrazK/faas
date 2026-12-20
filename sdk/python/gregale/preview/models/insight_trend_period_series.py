from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_event_series import InsightEventSeries


T = TypeVar("T", bound="InsightTrendPeriodSeries")


@_attrs_define
class InsightTrendPeriodSeries:
    """Insight trend period series."""

    events: InsightEventSeries
    """A product analytics event series."""
    comparison_events: InsightEventSeries | Unset = UNSET
    """A product analytics event series."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        events = self.events.to_dict()

        comparison_events: dict[str, Any] | Unset = UNSET
        if not isinstance(self.comparison_events, Unset):
            comparison_events = self.comparison_events.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "events": events,
            }
        )
        if comparison_events is not UNSET:
            field_dict["comparison_events"] = comparison_events

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_event_series import InsightEventSeries

        d = dict(src_dict)
        events = InsightEventSeries.from_dict(d.pop("events"))

        _comparison_events = d.pop("comparison_events", UNSET)
        comparison_events: InsightEventSeries | Unset
        if isinstance(_comparison_events, Unset):
            comparison_events = UNSET
        else:
            comparison_events = InsightEventSeries.from_dict(_comparison_events)

        insight_trend_period_series = cls(
            events=events,
            comparison_events=comparison_events,
        )

        insight_trend_period_series.additional_properties = d
        return insight_trend_period_series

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
