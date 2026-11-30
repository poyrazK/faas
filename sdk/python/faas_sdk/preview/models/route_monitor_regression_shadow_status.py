from typing import Literal

RouteMonitorRegressionShadowStatus = Literal["available", "incomplete_telemetry", "sample_limited"]

ROUTE_MONITOR_REGRESSION_SHADOW_STATUS_VALUES: set[RouteMonitorRegressionShadowStatus] = {
    "available",
    "incomplete_telemetry",
    "sample_limited",
}


def check_route_monitor_regression_shadow_status(value: str) -> RouteMonitorRegressionShadowStatus:
    if value in ROUTE_MONITOR_REGRESSION_SHADOW_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_MONITOR_REGRESSION_SHADOW_STATUS_VALUES!r}")
