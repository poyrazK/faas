from typing import Literal

RouteMonitorRegressionIncidentStatus = Literal["open", "recovered"]

ROUTE_MONITOR_REGRESSION_INCIDENT_STATUS_VALUES: set[RouteMonitorRegressionIncidentStatus] = {
    "open",
    "recovered",
}


def check_route_monitor_regression_incident_status(value: str) -> RouteMonitorRegressionIncidentStatus:
    if value in ROUTE_MONITOR_REGRESSION_INCIDENT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_MONITOR_REGRESSION_INCIDENT_STATUS_VALUES!r}")
