from typing import Literal

GetAppDebugRouteRecoveryMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"]

GET_APP_DEBUG_ROUTE_RECOVERY_METHOD_VALUES: set[GetAppDebugRouteRecoveryMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "PATCH",
    "POST",
    "PUT",
}


def check_get_app_debug_route_recovery_method(value: str) -> GetAppDebugRouteRecoveryMethod:
    if value in GET_APP_DEBUG_ROUTE_RECOVERY_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_APP_DEBUG_ROUTE_RECOVERY_METHOD_VALUES!r}")
