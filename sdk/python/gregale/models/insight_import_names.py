from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="InsightImportNames")


@_attrs_define
class InsightImportNames:
    """The event names and property keys an environment holds. An import adds no new one past events_max or properties_max;
    live events may.

    """

    events: list[str]
    events_max: int
    properties: list[str]
    properties_max: int
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        events = self.events

        events_max = self.events_max

        properties = self.properties

        properties_max = self.properties_max

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "events": events,
                "events_max": events_max,
                "properties": properties,
                "properties_max": properties_max,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        events = cast(list[str], d.pop("events"))

        events_max = d.pop("events_max")

        properties = cast(list[str], d.pop("properties"))

        properties_max = d.pop("properties_max")

        insight_import_names = cls(
            events=events,
            events_max=events_max,
            properties=properties,
            properties_max=properties_max,
        )

        insight_import_names.additional_properties = d
        return insight_import_names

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
