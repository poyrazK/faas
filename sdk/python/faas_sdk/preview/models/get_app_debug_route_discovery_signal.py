from typing import Literal

GetAppDebugRouteDiscoverySignal = Literal["errors", "latency"]

GET_APP_DEBUG_ROUTE_DISCOVERY_SIGNAL_VALUES: set[GetAppDebugRouteDiscoverySignal] = {
    "errors",
    "latency",
}


def check_get_app_debug_route_discovery_signal(
    value: str,
) -> GetAppDebugRouteDiscoverySignal:
    if value in GET_APP_DEBUG_ROUTE_DISCOVERY_SIGNAL_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {GET_APP_DEBUG_ROUTE_DISCOVERY_SIGNAL_VALUES!r}"
    )
