from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.platform_tenant_feature_route_response import PlatformTenantFeatureRouteResponse


T = TypeVar("T", bound="CreatePlatformTenantFeatureRouteResponse")


@_attrs_define
class CreatePlatformTenantFeatureRouteResponse:
    """The new feature route, and what still lets customers past it."""

    route: PlatformTenantFeatureRouteResponse
    """One feature route."""
    unrestricted_plans: list[str]
    """Plans without a feature list; their customers have every feature."""
    warnings: list[str]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        route = self.route.to_dict()

        unrestricted_plans = self.unrestricted_plans

        warnings = self.warnings

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "route": route,
                "unrestricted_plans": unrestricted_plans,
                "warnings": warnings,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.platform_tenant_feature_route_response import PlatformTenantFeatureRouteResponse

        d = dict(src_dict)
        route = PlatformTenantFeatureRouteResponse.from_dict(d.pop("route"))

        unrestricted_plans = cast(list[str], d.pop("unrestricted_plans"))

        warnings = cast(list[str], d.pop("warnings"))

        create_platform_tenant_feature_route_response = cls(
            route=route,
            unrestricted_plans=unrestricted_plans,
            warnings=warnings,
        )

        create_platform_tenant_feature_route_response.additional_properties = d
        return create_platform_tenant_feature_route_response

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
