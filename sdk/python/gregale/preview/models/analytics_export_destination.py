from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.analytics_export_destination_kind import (
    AnalyticsExportDestinationKind,
    check_analytics_export_destination_kind,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.analytics_export_destination_config import AnalyticsExportDestinationConfig


T = TypeVar("T", bound="AnalyticsExportDestination")


@_attrs_define
class AnalyticsExportDestination:
    """An analytics export destination; signing_secret is set only in the response that created a webhook destination."""

    id: UUID
    kind: AnalyticsExportDestinationKind
    name: str
    config: AnalyticsExportDestinationConfig
    enabled: bool
    cursor_event_id: int
    next_attempt_at: datetime.datetime
    created_at: datetime.datetime
    exported_through_day: datetime.date | Unset = UNSET
    last_success_at: datetime.datetime | Unset = UNSET
    last_error: str | Unset = UNSET
    signing_secret: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        kind: str = self.kind

        name = self.name

        config = self.config.to_dict()

        enabled = self.enabled

        cursor_event_id = self.cursor_event_id

        next_attempt_at = self.next_attempt_at.isoformat()

        created_at = self.created_at.isoformat()

        exported_through_day: str | Unset = UNSET
        if not isinstance(self.exported_through_day, Unset):
            exported_through_day = self.exported_through_day.isoformat()

        last_success_at: str | Unset = UNSET
        if not isinstance(self.last_success_at, Unset):
            last_success_at = self.last_success_at.isoformat()

        last_error = self.last_error

        signing_secret = self.signing_secret

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "kind": kind,
                "name": name,
                "config": config,
                "enabled": enabled,
                "cursor_event_id": cursor_event_id,
                "next_attempt_at": next_attempt_at,
                "created_at": created_at,
            }
        )
        if exported_through_day is not UNSET:
            field_dict["exported_through_day"] = exported_through_day
        if last_success_at is not UNSET:
            field_dict["last_success_at"] = last_success_at
        if last_error is not UNSET:
            field_dict["last_error"] = last_error
        if signing_secret is not UNSET:
            field_dict["signing_secret"] = signing_secret

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.analytics_export_destination_config import AnalyticsExportDestinationConfig

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        kind = check_analytics_export_destination_kind(d.pop("kind"))

        name = d.pop("name")

        config = AnalyticsExportDestinationConfig.from_dict(d.pop("config"))

        enabled = d.pop("enabled")

        cursor_event_id = d.pop("cursor_event_id")

        next_attempt_at = datetime.datetime.fromisoformat(d.pop("next_attempt_at"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        _exported_through_day = d.pop("exported_through_day", UNSET)
        exported_through_day: datetime.date | Unset
        if isinstance(_exported_through_day, Unset):
            exported_through_day = UNSET
        else:
            exported_through_day = datetime.date.fromisoformat(_exported_through_day)

        _last_success_at = d.pop("last_success_at", UNSET)
        last_success_at: datetime.datetime | Unset
        if isinstance(_last_success_at, Unset):
            last_success_at = UNSET
        else:
            last_success_at = datetime.datetime.fromisoformat(_last_success_at)

        last_error = d.pop("last_error", UNSET)

        signing_secret = d.pop("signing_secret", UNSET)

        analytics_export_destination = cls(
            id=id,
            kind=kind,
            name=name,
            config=config,
            enabled=enabled,
            cursor_event_id=cursor_event_id,
            next_attempt_at=next_attempt_at,
            created_at=created_at,
            exported_through_day=exported_through_day,
            last_success_at=last_success_at,
            last_error=last_error,
            signing_secret=signing_secret,
        )

        analytics_export_destination.additional_properties = d
        return analytics_export_destination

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
