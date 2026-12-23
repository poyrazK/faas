from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.platform_tenant_feature_route_response import PlatformTenantFeatureRouteResponse


T = TypeVar("T", bound="PlatformTenantFeatureRouteListResponse")


@_attrs_define
class PlatformTenantFeatureRouteListResponse:
    """An app's feature routes by path."""

    routes: list[PlatformTenantFeatureRouteResponse]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        routes = []
        for routes_item_data in self.routes:
            routes_item = routes_item_data.to_dict()
            routes.append(routes_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "routes": routes,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.platform_tenant_feature_route_response import PlatformTenantFeatureRouteResponse

        d = dict(src_dict)
        routes = []
        _routes = d.pop("routes")
        for routes_item_data in _routes:
            routes_item = PlatformTenantFeatureRouteResponse.from_dict(routes_item_data)

            routes.append(routes_item)

        platform_tenant_feature_route_list_response = cls(
            routes=routes,
        )

        platform_tenant_feature_route_list_response.additional_properties = d
        return platform_tenant_feature_route_list_response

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
