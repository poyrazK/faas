from typing import Literal

RouteMonitorRegressionIncidentMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"]

ROUTE_MONITOR_REGRESSION_INCIDENT_METHOD_VALUES: set[RouteMonitorRegressionIncidentMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "PATCH",
    "POST",
    "PUT",
}


def check_route_monitor_regression_incident_method(value: str) -> RouteMonitorRegressionIncidentMethod:
    if value in ROUTE_MONITOR_REGRESSION_INCIDENT_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_MONITOR_REGRESSION_INCIDENT_METHOD_VALUES!r}")
