from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseEventRecoveryReceipt")


@_attrs_define
class ReleaseEventRecoveryReceipt:
    """An original event receipt with evidence relevant to release recovery."""

    event_source: str
    event_id: str
    accepted_at: datetime.datetime
    receipt_url: str
    routing_failure_code: str | Unset = UNSET
    """Original pre-enqueue routing failure confirmed by an incident recovery preview."""
    routing_failed_at: datetime.datetime | Unset = UNSET
    """When the original pre-enqueue routing attempt failed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        event_source = self.event_source

        event_id = self.event_id

        accepted_at = self.accepted_at.isoformat()

        receipt_url = self.receipt_url

        routing_failure_code = self.routing_failure_code

        routing_failed_at: str | Unset = UNSET
        if not isinstance(self.routing_failed_at, Unset):
            routing_failed_at = self.routing_failed_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "event_source": event_source,
                "event_id": event_id,
                "accepted_at": accepted_at,
                "receipt_url": receipt_url,
            }
        )
        if routing_failure_code is not UNSET:
            field_dict["routing_failure_code"] = routing_failure_code
        if routing_failed_at is not UNSET:
            field_dict["routing_failed_at"] = routing_failed_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        event_source = d.pop("event_source")

        event_id = d.pop("event_id")

        accepted_at = datetime.datetime.fromisoformat(d.pop("accepted_at"))

        receipt_url = d.pop("receipt_url")

        routing_failure_code = d.pop("routing_failure_code", UNSET)

        _routing_failed_at = d.pop("routing_failed_at", UNSET)
        routing_failed_at: datetime.datetime | Unset
        if isinstance(_routing_failed_at, Unset):
            routing_failed_at = UNSET
        else:
            routing_failed_at = datetime.datetime.fromisoformat(_routing_failed_at)

        release_event_recovery_receipt = cls(
            event_source=event_source,
            event_id=event_id,
            accepted_at=accepted_at,
            receipt_url=receipt_url,
            routing_failure_code=routing_failure_code,
            routing_failed_at=routing_failed_at,
        )

        release_event_recovery_receipt.additional_properties = d
        return release_event_recovery_receipt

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
