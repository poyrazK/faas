from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.platform_tenant_feature_access_source import (
    PlatformTenantFeatureAccessSource,
    check_platform_tenant_feature_access_source,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PlatformTenantFeatureAccess")


@_attrs_define
class PlatformTenantFeatureAccess:
    """One feature and whether the tenant has it."""

    key: str
    name: str
    allowed: bool
    source: PlatformTenantFeatureAccessSource | Unset = UNSET
    """Why the tenant has it; absent when it does not."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        name = self.name

        allowed = self.allowed

        source: str | Unset = UNSET
        if not isinstance(self.source, Unset):
            source = self.source

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
                "name": name,
                "allowed": allowed,
            }
        )
        if source is not UNSET:
            field_dict["source"] = source

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key = d.pop("key")

        name = d.pop("name")

        allowed = d.pop("allowed")

        _source = d.pop("source", UNSET)
        source: PlatformTenantFeatureAccessSource | Unset
        if isinstance(_source, Unset):
            source = UNSET
        else:
            source = check_platform_tenant_feature_access_source(_source)

        platform_tenant_feature_access = cls(
            key=key,
            name=name,
            allowed=allowed,
            source=source,
        )

        platform_tenant_feature_access.additional_properties = d
        return platform_tenant_feature_access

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
