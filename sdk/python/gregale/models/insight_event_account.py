from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="InsightEventAccount")


@_attrs_define
class InsightEventAccount:
    """Insight event account."""

    customer_id: UUID
    events: int
    first_at: datetime.datetime
    last_at: datetime.datetime
    name: str | Unset = UNSET
    external_ref: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        customer_id = str(self.customer_id)

        events = self.events

        first_at = self.first_at.isoformat()

        last_at = self.last_at.isoformat()

        name = self.name

        external_ref = self.external_ref

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "customer_id": customer_id,
                "events": events,
                "first_at": first_at,
                "last_at": last_at,
            }
        )
        if name is not UNSET:
            field_dict["name"] = name
        if external_ref is not UNSET:
            field_dict["external_ref"] = external_ref

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        customer_id = UUID(d.pop("customer_id"))

        events = d.pop("events")

        first_at = datetime.datetime.fromisoformat(d.pop("first_at"))

        last_at = datetime.datetime.fromisoformat(d.pop("last_at"))

        name = d.pop("name", UNSET)

        external_ref = d.pop("external_ref", UNSET)

        insight_event_account = cls(
            customer_id=customer_id,
            events=events,
            first_at=first_at,
            last_at=last_at,
            name=name,
            external_ref=external_ref,
        )

        insight_event_account.additional_properties = d
        return insight_event_account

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
