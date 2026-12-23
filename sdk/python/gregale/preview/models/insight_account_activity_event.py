from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.insight_account_activity_event_properties import InsightAccountActivityEventProperties


T = TypeVar("T", bound="InsightAccountActivityEvent")


@_attrs_define
class InsightAccountActivityEvent:
    """Insight account activity event."""

    id: str
    """Stable decimal event ID."""
    event: str
    at: datetime.datetime
    properties: InsightAccountActivityEventProperties
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        event = self.event

        at = self.at.isoformat()

        properties = self.properties.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "event": event,
                "at": at,
                "properties": properties,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_account_activity_event_properties import InsightAccountActivityEventProperties

        d = dict(src_dict)
        id = d.pop("id")

        event = d.pop("event")

        at = datetime.datetime.fromisoformat(d.pop("at"))

        properties = InsightAccountActivityEventProperties.from_dict(d.pop("properties"))

        insight_account_activity_event = cls(
            id=id,
            event=event,
            at=at,
            properties=properties,
        )

        insight_account_activity_event.additional_properties = d
        return insight_account_activity_event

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
