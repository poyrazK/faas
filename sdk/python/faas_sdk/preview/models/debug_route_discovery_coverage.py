from typing import Literal

DebugRouteDiscoveryCoverage = Literal["observed_only", "unavailable"]

DEBUG_ROUTE_DISCOVERY_COVERAGE_VALUES: set[DebugRouteDiscoveryCoverage] = {
    "observed_only",
    "unavailable",
}


def check_debug_route_discovery_coverage(value: str) -> DebugRouteDiscoveryCoverage:
    if value in DEBUG_ROUTE_DISCOVERY_COVERAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {DEBUG_ROUTE_DISCOVERY_COVERAGE_VALUES!r}"
    )
