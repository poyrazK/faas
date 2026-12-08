from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.analytics_export_event_source import AnalyticsExportEventSource, check_analytics_export_event_source
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.analytics_export_event_flags import AnalyticsExportEventFlags
    from ..models.analytics_export_event_properties import AnalyticsExportEventProperties


T = TypeVar("T", bound="AnalyticsExportEvent")


@_attrs_define
class AnalyticsExportEvent:
    """One exported analytics event (an NDJSON line)."""

    id: int
    name: str
    at: datetime.datetime
    customer_id: UUID
    value: int
    properties: AnalyticsExportEventProperties
    flags: AnalyticsExportEventFlags
    source: AnalyticsExportEventSource
    subject_hash: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        name = self.name

        at = self.at.isoformat()

        customer_id = str(self.customer_id)

        value = self.value

        properties = self.properties.to_dict()

        flags = self.flags.to_dict()

        source: str = self.source

        subject_hash = self.subject_hash

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "name": name,
                "at": at,
                "customer_id": customer_id,
                "value": value,
                "properties": properties,
                "flags": flags,
                "source": source,
            }
        )
        if subject_hash is not UNSET:
            field_dict["subject_hash"] = subject_hash

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_export_event_flags import AnalyticsExportEventFlags
        from ..models.analytics_export_event_properties import AnalyticsExportEventProperties

        d = dict(src_dict)
        id = d.pop("id")

        name = d.pop("name")

        at = datetime.datetime.fromisoformat(d.pop("at"))

        customer_id = UUID(d.pop("customer_id"))

        value = d.pop("value")

        properties = AnalyticsExportEventProperties.from_dict(d.pop("properties"))

        flags = AnalyticsExportEventFlags.from_dict(d.pop("flags"))

        source = check_analytics_export_event_source(d.pop("source"))

        subject_hash = d.pop("subject_hash", UNSET)

        analytics_export_event = cls(
            id=id,
            name=name,
            at=at,
            customer_id=customer_id,
            value=value,
            properties=properties,
            flags=flags,
            source=source,
            subject_hash=subject_hash,
        )

        analytics_export_event.additional_properties = d
        return analytics_export_event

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
