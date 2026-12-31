from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_notes_delivery_last import ReleaseNotesDeliveryLast


T = TypeVar("T", bound="ReleaseNotesDelivery")


@_attrs_define
class ReleaseNotesDelivery:
    """Where an app's release notes are sent when a release takes over production."""

    app: str
    enabled: bool
    notify_channels: list[str]
    """Slack and email channels that still exist."""
    webhooks: int
    """App and account webhooks whose events name release.notes.ready."""
    enabled_at: datetime.datetime | Unset = UNSET
    """Releases that took over before this are not announced."""
    updated_by: str | Unset = UNSET
    last: ReleaseNotesDeliveryLast | Unset = UNSET
    """The newest release announced."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        enabled = self.enabled

        notify_channels = self.notify_channels

        webhooks = self.webhooks

        enabled_at: str | Unset = UNSET
        if not isinstance(self.enabled_at, Unset):
            enabled_at = self.enabled_at.isoformat()

        updated_by = self.updated_by

        last: dict[str, Any] | Unset = UNSET
        if not isinstance(self.last, Unset):
            last = self.last.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "enabled": enabled,
                "notify_channels": notify_channels,
                "webhooks": webhooks,
            }
        )
        if enabled_at is not UNSET:
            field_dict["enabled_at"] = enabled_at
        if updated_by is not UNSET:
            field_dict["updated_by"] = updated_by
        if last is not UNSET:
            field_dict["last"] = last

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_notes_delivery_last import ReleaseNotesDeliveryLast

        d = dict(src_dict)
        app = d.pop("app")

        enabled = d.pop("enabled")

        notify_channels = cast(list[str], d.pop("notify_channels"))

        webhooks = d.pop("webhooks")

        _enabled_at = d.pop("enabled_at", UNSET)
        enabled_at: datetime.datetime | Unset
        if isinstance(_enabled_at, Unset):
            enabled_at = UNSET
        else:
            enabled_at = datetime.datetime.fromisoformat(_enabled_at)

        updated_by = d.pop("updated_by", UNSET)

        _last = d.pop("last", UNSET)
        last: ReleaseNotesDeliveryLast | Unset
        if isinstance(_last, Unset):
            last = UNSET
        else:
            last = ReleaseNotesDeliveryLast.from_dict(_last)

        release_notes_delivery = cls(
            app=app,
            enabled=enabled,
            notify_channels=notify_channels,
            webhooks=webhooks,
            enabled_at=enabled_at,
            updated_by=updated_by,
            last=last,
        )

        release_notes_delivery.additional_properties = d
        return release_notes_delivery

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
