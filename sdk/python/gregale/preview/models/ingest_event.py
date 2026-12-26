from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.ingest_event_flags import IngestEventFlags
    from ..models.ingest_event_properties import IngestEventProperties


T = TypeVar("T", bound="IngestEvent")


@_attrs_define
class IngestEvent:
    """One event for POST /v1/events: a FlagEvent whose customer is named by customer_id or customer_ref. A browser key may
    leave both out when subject is set, for a visitor who has not signed up.

    """

    name: str
    customer_id: UUID | Unset = UNSET
    customer_ref: str | Unset = UNSET
    """The platform tenant's external reference."""
    value: int | Unset = UNSET
    at: datetime.datetime | Unset = UNSET
    subject: str | Unset = UNSET
    properties: IngestEventProperties | Unset = UNSET
    flags: IngestEventFlags | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        customer_id: str | Unset = UNSET
        if not isinstance(self.customer_id, Unset):
            customer_id = str(self.customer_id)

        customer_ref = self.customer_ref

        value = self.value

        at: str | Unset = UNSET
        if not isinstance(self.at, Unset):
            at = self.at.isoformat()

        subject = self.subject

        properties: dict[str, Any] | Unset = UNSET
        if not isinstance(self.properties, Unset):
            properties = self.properties.to_dict()

        flags: dict[str, Any] | Unset = UNSET
        if not isinstance(self.flags, Unset):
            flags = self.flags.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "name": name,
            }
        )
        if customer_id is not UNSET:
            field_dict["customer_id"] = customer_id
        if customer_ref is not UNSET:
            field_dict["customer_ref"] = customer_ref
        if value is not UNSET:
            field_dict["value"] = value
        if at is not UNSET:
            field_dict["at"] = at
        if subject is not UNSET:
            field_dict["subject"] = subject
        if properties is not UNSET:
            field_dict["properties"] = properties
        if flags is not UNSET:
            field_dict["flags"] = flags

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.ingest_event_flags import IngestEventFlags
        from ..models.ingest_event_properties import IngestEventProperties

        d = dict(src_dict)
        name = d.pop("name")

        _customer_id = d.pop("customer_id", UNSET)
        customer_id: UUID | Unset
        if isinstance(_customer_id, Unset):
            customer_id = UNSET
        else:
            customer_id = UUID(_customer_id)

        customer_ref = d.pop("customer_ref", UNSET)

        value = d.pop("value", UNSET)

        _at = d.pop("at", UNSET)
        at: datetime.datetime | Unset
        if isinstance(_at, Unset):
            at = UNSET
        else:
            at = datetime.datetime.fromisoformat(_at)

        subject = d.pop("subject", UNSET)

        _properties = d.pop("properties", UNSET)
        properties: IngestEventProperties | Unset
        if isinstance(_properties, Unset):
            properties = UNSET
        else:
            properties = IngestEventProperties.from_dict(_properties)

        _flags = d.pop("flags", UNSET)
        flags: IngestEventFlags | Unset
        if isinstance(_flags, Unset):
            flags = UNSET
        else:
            flags = IngestEventFlags.from_dict(_flags)

        ingest_event = cls(
            name=name,
            customer_id=customer_id,
            customer_ref=customer_ref,
            value=value,
            at=at,
            subject=subject,
            properties=properties,
            flags=flags,
        )

        return ingest_event
