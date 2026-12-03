from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.event_routing_impact_change import EventRoutingImpactChange


T = TypeVar("T", bound="EventRoutingImpactExample")


@_attrs_define
class EventRoutingImpactExample:
    """One retained event that gains or loses a matching subscription."""

    event_id: str
    event_source: str
    event_type: str
    accepted_at: datetime.datetime
    receipt_url: str
    changes: list[EventRoutingImpactChange]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        event_id = self.event_id

        event_source = self.event_source

        event_type = self.event_type

        accepted_at = self.accepted_at.isoformat()

        receipt_url = self.receipt_url

        changes = []
        for changes_item_data in self.changes:
            changes_item = changes_item_data.to_dict()
            changes.append(changes_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "event_id": event_id,
                "event_source": event_source,
                "event_type": event_type,
                "accepted_at": accepted_at,
                "receipt_url": receipt_url,
                "changes": changes,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.event_routing_impact_change import EventRoutingImpactChange

        d = dict(src_dict)
        event_id = d.pop("event_id")

        event_source = d.pop("event_source")

        event_type = d.pop("event_type")

        accepted_at = datetime.datetime.fromisoformat(d.pop("accepted_at"))

        receipt_url = d.pop("receipt_url")

        changes = []
        _changes = d.pop("changes")
        for changes_item_data in _changes:
            changes_item = EventRoutingImpactChange.from_dict(changes_item_data)

            changes.append(changes_item)

        event_routing_impact_example = cls(
            event_id=event_id,
            event_source=event_source,
            event_type=event_type,
            accepted_at=accepted_at,
            receipt_url=receipt_url,
            changes=changes,
        )

        event_routing_impact_example.additional_properties = d
        return event_routing_impact_example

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
