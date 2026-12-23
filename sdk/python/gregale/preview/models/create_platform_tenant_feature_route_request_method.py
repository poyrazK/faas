from typing import Literal

CreatePlatformTenantFeatureRouteRequestMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"]

CREATE_PLATFORM_TENANT_FEATURE_ROUTE_REQUEST_METHOD_VALUES: set[CreatePlatformTenantFeatureRouteRequestMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "PATCH",
    "POST",
    "PUT",
}


def check_create_platform_tenant_feature_route_request_method(
    value: str,
) -> CreatePlatformTenantFeatureRouteRequestMethod:
    if value in CREATE_PLATFORM_TENANT_FEATURE_ROUTE_REQUEST_METHOD_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {CREATE_PLATFORM_TENANT_FEATURE_ROUTE_REQUEST_METHOD_VALUES!r}"
    )
