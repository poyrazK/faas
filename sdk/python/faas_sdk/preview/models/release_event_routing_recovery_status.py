from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_event_routing_recovery_status_item import ReleaseEventRoutingRecoveryStatusItem


T = TypeVar("T", bound="ReleaseEventRoutingRecoveryStatus")


@_attrs_define
class ReleaseEventRoutingRecoveryStatus:
    """Progress of approved deliveries for a restored routing incident."""

    incident_id: UUID
    observed_at: datetime.datetime
    items: list[ReleaseEventRoutingRecoveryStatusItem]
    next_cursor: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        incident_id = str(self.incident_id)

        observed_at = self.observed_at.isoformat()

        items = []
        for items_item_data in self.items:
            items_item = items_item_data.to_dict()
            items.append(items_item)

        next_cursor = self.next_cursor

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "incident_id": incident_id,
                "observed_at": observed_at,
                "items": items,
            }
        )
        if next_cursor is not UNSET:
            field_dict["next_cursor"] = next_cursor

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_event_routing_recovery_status_item import ReleaseEventRoutingRecoveryStatusItem

        d = dict(src_dict)
        incident_id = UUID(d.pop("incident_id"))

        observed_at = datetime.datetime.fromisoformat(d.pop("observed_at"))

        items = []
        _items = d.pop("items")
        for items_item_data in _items:
            items_item = ReleaseEventRoutingRecoveryStatusItem.from_dict(items_item_data)

            items.append(items_item)

        next_cursor = d.pop("next_cursor", UNSET)

        release_event_routing_recovery_status = cls(
            incident_id=incident_id,
            observed_at=observed_at,
            items=items,
            next_cursor=next_cursor,
        )

        release_event_routing_recovery_status.additional_properties = d
        return release_event_routing_recovery_status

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
