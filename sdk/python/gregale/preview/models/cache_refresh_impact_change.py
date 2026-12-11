from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="CacheRefreshImpactChange")


@_attrs_define
class CacheRefreshImpactChange:
    """The recorded change to the cache rule’s refresh mode."""

    changed_at: datetime.datetime
    before_only_when_awake: bool
    after_only_when_awake: bool
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        changed_at = self.changed_at.isoformat()

        before_only_when_awake = self.before_only_when_awake

        after_only_when_awake = self.after_only_when_awake

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "changed_at": changed_at,
                "before_only_when_awake": before_only_when_awake,
                "after_only_when_awake": after_only_when_awake,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        changed_at = datetime.datetime.fromisoformat(d.pop("changed_at"))

        before_only_when_awake = d.pop("before_only_when_awake")

        after_only_when_awake = d.pop("after_only_when_awake")

        cache_refresh_impact_change = cls(
            changed_at=changed_at,
            before_only_when_awake=before_only_when_awake,
            after_only_when_awake=after_only_when_awake,
        )

        cache_refresh_impact_change.additional_properties = d
        return cache_refresh_impact_change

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
