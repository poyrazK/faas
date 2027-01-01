from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_import_event_properties import InsightImportEventProperties


T = TypeVar("T", bound="InsightImportEvent")


@_attrs_define
class InsightImportEvent:
    """One past event. customer_id or customer_ref names a customer, subject an end user."""

    name: str
    at: datetime.datetime
    subject: str | Unset = UNSET
    customer_id: str | Unset = UNSET
    customer_ref: str | Unset = UNSET
    """External reference of the platform tenant the past event belongs to."""
    value: int | Unset = UNSET
    properties: InsightImportEventProperties | Unset = UNSET

    def to_dict(self) -> dict[str, Any]:
        name = self.name

        at = self.at.isoformat()

        subject = self.subject

        customer_id = self.customer_id

        customer_ref = self.customer_ref

        value = self.value

        properties: dict[str, Any] | Unset = UNSET
        if not isinstance(self.properties, Unset):
            properties = self.properties.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "name": name,
                "at": at,
            }
        )
        if subject is not UNSET:
            field_dict["subject"] = subject
        if customer_id is not UNSET:
            field_dict["customer_id"] = customer_id
        if customer_ref is not UNSET:
            field_dict["customer_ref"] = customer_ref
        if value is not UNSET:
            field_dict["value"] = value
        if properties is not UNSET:
            field_dict["properties"] = properties

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_import_event_properties import InsightImportEventProperties

        d = dict(src_dict)
        name = d.pop("name")

        at = datetime.datetime.fromisoformat(d.pop("at"))

        subject = d.pop("subject", UNSET)

        customer_id = d.pop("customer_id", UNSET)

        customer_ref = d.pop("customer_ref", UNSET)

        value = d.pop("value", UNSET)

        _properties = d.pop("properties", UNSET)
        properties: InsightImportEventProperties | Unset
        if isinstance(_properties, Unset):
            properties = UNSET
        else:
            properties = InsightImportEventProperties.from_dict(_properties)

        insight_import_event = cls(
            name=name,
            at=at,
            subject=subject,
            customer_id=customer_id,
            customer_ref=customer_ref,
            value=value,
            properties=properties,
        )

        return insight_import_event
