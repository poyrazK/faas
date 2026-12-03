from typing import Literal

GetAppDebugRouteRecoverySignal = Literal["errors", "latency"]

GET_APP_DEBUG_ROUTE_RECOVERY_SIGNAL_VALUES: set[GetAppDebugRouteRecoverySignal] = {
    "errors",
    "latency",
}


def check_get_app_debug_route_recovery_signal(
    value: str,
) -> GetAppDebugRouteRecoverySignal:
    if value in GET_APP_DEBUG_ROUTE_RECOVERY_SIGNAL_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_APP_DEBUG_ROUTE_RECOVERY_SIGNAL_VALUES!r}")
