from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.create_platform_tenant_feature_route_request_method import (
    CreatePlatformTenantFeatureRouteRequestMethod,
    check_create_platform_tenant_feature_route_request_method,
)
from ..types import UNSET, Unset

T = TypeVar("T", bound="CreatePlatformTenantFeatureRouteRequest")


@_attrs_define
class CreatePlatformTenantFeatureRouteRequest:
    """The requests that need a feature."""

    path: str
    """Path glob, as in edge rules: a trailing /* or /** covers everything below."""
    feature: str
    method: CreatePlatformTenantFeatureRouteRequestMethod | Unset = UNSET
    """Method the route covers; every method when absent. GET covers HEAD."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        feature = self.feature

        method: str | Unset = UNSET
        if not isinstance(self.method, Unset):
            method = self.method

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
                "feature": feature,
            }
        )
        if method is not UNSET:
            field_dict["method"] = method

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        path = d.pop("path")

        feature = d.pop("feature")

        _method = d.pop("method", UNSET)
        method: CreatePlatformTenantFeatureRouteRequestMethod | Unset
        if isinstance(_method, Unset):
            method = UNSET
        else:
            method = check_create_platform_tenant_feature_route_request_method(_method)

        create_platform_tenant_feature_route_request = cls(
            path=path,
            feature=feature,
            method=method,
        )

        create_platform_tenant_feature_route_request.additional_properties = d
        return create_platform_tenant_feature_route_request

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
