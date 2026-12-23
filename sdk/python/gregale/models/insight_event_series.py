from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.insight_event_series_interval import InsightEventSeriesInterval, check_insight_event_series_interval
from ..models.insight_event_series_unit import InsightEventSeriesUnit, check_insight_event_series_unit
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_event_point import InsightEventPoint
    from ..models.insight_event_property_series import InsightEventPropertySeries
    from ..models.insight_trend_cohort import InsightTrendCohort


T = TypeVar("T", bound="InsightEventSeries")


@_attrs_define
class InsightEventSeries:
    """A product analytics event series."""

    event: str
    unit: InsightEventSeriesUnit
    interval: InsightEventSeriesInterval
    from_: datetime.datetime
    until: datetime.datetime
    points: list[InsightEventPoint]
    by: str | Unset = UNSET
    property_keys: list[str] | Unset = UNSET
    property_series: list[InsightEventPropertySeries] | Unset = UNSET
    """Literal property value series. The points field still counts all matching events and distinct units
    independently."""
    cohort: InsightTrendCohort | Unset = UNSET
    """Materialized live cohort membership used by the report."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        event = self.event

        unit: str = self.unit

        interval: str = self.interval

        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        points = []
        for points_item_data in self.points:
            points_item = points_item_data.to_dict()
            points.append(points_item)

        by = self.by

        property_keys: list[str] | Unset = UNSET
        if not isinstance(self.property_keys, Unset):
            property_keys = self.property_keys

        property_series: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.property_series, Unset):
            property_series = []
            for property_series_item_data in self.property_series:
                property_series_item = property_series_item_data.to_dict()
                property_series.append(property_series_item)

        cohort: dict[str, Any] | Unset = UNSET
        if not isinstance(self.cohort, Unset):
            cohort = self.cohort.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "event": event,
                "unit": unit,
                "interval": interval,
                "from": from_,
                "until": until,
                "points": points,
            }
        )
        if by is not UNSET:
            field_dict["by"] = by
        if property_keys is not UNSET:
            field_dict["property_keys"] = property_keys
        if property_series is not UNSET:
            field_dict["property_series"] = property_series
        if cohort is not UNSET:
            field_dict["cohort"] = cohort

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_event_point import InsightEventPoint
        from ..models.insight_event_property_series import InsightEventPropertySeries
        from ..models.insight_trend_cohort import InsightTrendCohort

        d = dict(src_dict)
        event = d.pop("event")

        unit = check_insight_event_series_unit(d.pop("unit"))

        interval = check_insight_event_series_interval(d.pop("interval"))

        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        points = []
        _points = d.pop("points")
        for points_item_data in _points:
            points_item = InsightEventPoint.from_dict(points_item_data)

            points.append(points_item)

        by = d.pop("by", UNSET)

        property_keys = cast(list[str], d.pop("property_keys", UNSET))

        _property_series = d.pop("property_series", UNSET)
        property_series: list[InsightEventPropertySeries] | Unset = UNSET
        if _property_series is not UNSET:
            property_series = []
            for property_series_item_data in _property_series:
                property_series_item = InsightEventPropertySeries.from_dict(property_series_item_data)

                property_series.append(property_series_item)

        _cohort = d.pop("cohort", UNSET)
        cohort: InsightTrendCohort | Unset
        if isinstance(_cohort, Unset):
            cohort = UNSET
        else:
            cohort = InsightTrendCohort.from_dict(_cohort)

        insight_event_series = cls(
            event=event,
            unit=unit,
            interval=interval,
            from_=from_,
            until=until,
            points=points,
            by=by,
            property_keys=property_keys,
            property_series=property_series,
            cohort=cohort,
        )

        insight_event_series.additional_properties = d
        return insight_event_series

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
