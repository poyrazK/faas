from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="CacheWakeRefillControl")


@_attrs_define
class CacheWakeRefillControl:
    """The current after-wake refill setting and when it changed for a route."""

    paused: bool
    changed_at: datetime.datetime
    enabled_since: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        paused = self.paused

        changed_at = self.changed_at.isoformat()

        enabled_since: str | Unset = UNSET
        if not isinstance(self.enabled_since, Unset):
            enabled_since = self.enabled_since.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "paused": paused,
                "changed_at": changed_at,
            }
        )
        if enabled_since is not UNSET:
            field_dict["enabled_since"] = enabled_since

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        paused = d.pop("paused")

        changed_at = datetime.datetime.fromisoformat(d.pop("changed_at"))

        _enabled_since = d.pop("enabled_since", UNSET)
        enabled_since: datetime.datetime | Unset
        if isinstance(_enabled_since, Unset):
            enabled_since = UNSET
        else:
            enabled_since = datetime.datetime.fromisoformat(_enabled_since)

        cache_wake_refill_control = cls(
            paused=paused,
            changed_at=changed_at,
            enabled_since=enabled_since,
        )

        cache_wake_refill_control.additional_properties = d
        return cache_wake_refill_control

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
