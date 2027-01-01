from typing import Literal

DebugRouteStartupGroup = Literal["cold-start", "warm"]

DEBUG_ROUTE_STARTUP_GROUP_VALUES: set[DebugRouteStartupGroup] = {
    "cold-start",
    "warm",
}


def check_debug_route_startup_group(value: str) -> DebugRouteStartupGroup:
    if value in DEBUG_ROUTE_STARTUP_GROUP_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEBUG_ROUTE_STARTUP_GROUP_VALUES!r}")
