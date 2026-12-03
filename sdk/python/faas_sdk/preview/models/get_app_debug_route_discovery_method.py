from typing import Literal

GetAppDebugRouteDiscoveryMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"]

GET_APP_DEBUG_ROUTE_DISCOVERY_METHOD_VALUES: set[GetAppDebugRouteDiscoveryMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "PATCH",
    "POST",
    "PUT",
}


def check_get_app_debug_route_discovery_method(
    value: str,
) -> GetAppDebugRouteDiscoveryMethod:
    if value in GET_APP_DEBUG_ROUTE_DISCOVERY_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_APP_DEBUG_ROUTE_DISCOVERY_METHOD_VALUES!r}")
