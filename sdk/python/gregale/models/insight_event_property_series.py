from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.insight_event_point import InsightEventPoint


T = TypeVar("T", bound="InsightEventPropertySeries")


@_attrs_define
class InsightEventPropertySeries:
    """One literal property value and its counts per bucket."""

    value: str
    points: list[InsightEventPoint]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        value = self.value

        points = []
        for points_item_data in self.points:
            points_item = points_item_data.to_dict()
            points.append(points_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "value": value,
                "points": points,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_event_point import InsightEventPoint

        d = dict(src_dict)
        value = d.pop("value")

        points = []
        _points = d.pop("points")
        for points_item_data in _points:
            points_item = InsightEventPoint.from_dict(points_item_data)

            points.append(points_item)

        insight_event_property_series = cls(
            value=value,
            points=points,
        )

        insight_event_property_series.additional_properties = d
        return insight_event_property_series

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
