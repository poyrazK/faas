from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.platform_tenant_feature_access import PlatformTenantFeatureAccess


T = TypeVar("T", bound="PlatformTenantSelfFeaturesResponse")


@_attrs_define
class PlatformTenantSelfFeaturesResponse:
    """What the calling tenant has now."""

    tenant_id: UUID
    restricted: bool
    """False when the tenant has every feature."""
    features: list[PlatformTenantFeatureAccess]
    next_change_at: datetime.datetime | Unset = UNSET
    """When this answer may next change: a new plan starts or a granted feature ends."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        tenant_id = str(self.tenant_id)

        restricted = self.restricted

        features = []
        for features_item_data in self.features:
            features_item = features_item_data.to_dict()
            features.append(features_item)

        next_change_at: str | Unset = UNSET
        if not isinstance(self.next_change_at, Unset):
            next_change_at = self.next_change_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "tenant_id": tenant_id,
                "restricted": restricted,
                "features": features,
            }
        )
        if next_change_at is not UNSET:
            field_dict["next_change_at"] = next_change_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.platform_tenant_feature_access import PlatformTenantFeatureAccess

        d = dict(src_dict)
        tenant_id = UUID(d.pop("tenant_id"))

        restricted = d.pop("restricted")

        features = []
        _features = d.pop("features")
        for features_item_data in _features:
            features_item = PlatformTenantFeatureAccess.from_dict(features_item_data)

            features.append(features_item)

        _next_change_at = d.pop("next_change_at", UNSET)
        next_change_at: datetime.datetime | Unset
        if isinstance(_next_change_at, Unset):
            next_change_at = UNSET
        else:
            next_change_at = datetime.datetime.fromisoformat(_next_change_at)

        platform_tenant_self_features_response = cls(
            tenant_id=tenant_id,
            restricted=restricted,
            features=features,
            next_change_at=next_change_at,
        )

        platform_tenant_self_features_response.additional_properties = d
        return platform_tenant_self_features_response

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
