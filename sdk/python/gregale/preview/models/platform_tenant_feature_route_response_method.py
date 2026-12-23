from typing import Literal

PlatformTenantFeatureRouteResponseMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"]

PLATFORM_TENANT_FEATURE_ROUTE_RESPONSE_METHOD_VALUES: set[PlatformTenantFeatureRouteResponseMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "PATCH",
    "POST",
    "PUT",
}


def check_platform_tenant_feature_route_response_method(value: str) -> PlatformTenantFeatureRouteResponseMethod:
    if value in PLATFORM_TENANT_FEATURE_ROUTE_RESPONSE_METHOD_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PLATFORM_TENANT_FEATURE_ROUTE_RESPONSE_METHOD_VALUES!r}"
    )
