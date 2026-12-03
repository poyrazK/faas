from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseEventRoutingReceiptWatchRequest")


@_attrs_define
class ReleaseEventRoutingReceiptWatchRequest:
    """Identifies the original event receipt and acceptance time to watch."""

    event_source: str
    event_id: str
    expected_accepted_at: datetime.datetime
    """Exact platform acceptance timestamp from the reviewed receipt."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        event_source = self.event_source

        event_id = self.event_id

        expected_accepted_at = self.expected_accepted_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "event_source": event_source,
                "event_id": event_id,
                "expected_accepted_at": expected_accepted_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        event_source = d.pop("event_source")

        event_id = d.pop("event_id")

        expected_accepted_at = datetime.datetime.fromisoformat(d.pop("expected_accepted_at"))

        release_event_routing_receipt_watch_request = cls(
            event_source=event_source,
            event_id=event_id,
            expected_accepted_at=expected_accepted_at,
        )

        release_event_routing_receipt_watch_request.additional_properties = d
        return release_event_routing_receipt_watch_request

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
