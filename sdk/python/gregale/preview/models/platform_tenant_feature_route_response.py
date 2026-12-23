from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.platform_tenant_feature_route_response_method import (
    PlatformTenantFeatureRouteResponseMethod,
    check_platform_tenant_feature_route_response_method,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="PlatformTenantFeatureRouteResponse")


@_attrs_define
class PlatformTenantFeatureRouteResponse:
    """One feature route."""

    id: UUID
    path: str
    feature: str
    created_at: datetime.datetime
    method: PlatformTenantFeatureRouteResponseMethod | Unset = UNSET
    """Absent when the route covers every method."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        path = self.path

        feature = self.feature

        created_at = self.created_at.isoformat()

        method: str | Unset = UNSET
        if not isinstance(self.method, Unset):
            method = self.method

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "path": path,
                "feature": feature,
                "created_at": created_at,
            }
        )
        if method is not UNSET:
            field_dict["method"] = method

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        path = d.pop("path")

        feature = d.pop("feature")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        _method = d.pop("method", UNSET)
        method: PlatformTenantFeatureRouteResponseMethod | Unset
        if isinstance(_method, Unset):
            method = UNSET
        else:
            method = check_platform_tenant_feature_route_response_method(_method)

        platform_tenant_feature_route_response = cls(
            id=id,
            path=path,
            feature=feature,
            created_at=created_at,
            method=method,
        )

        platform_tenant_feature_route_response.additional_properties = d
        return platform_tenant_feature_route_response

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
