from typing import Literal

RouteReleaseVerdictSignalMetric = Literal["p95_ms", "server_error_rate_pct"]

ROUTE_RELEASE_VERDICT_SIGNAL_METRIC_VALUES: set[RouteReleaseVerdictSignalMetric] = {
    "p95_ms",
    "server_error_rate_pct",
}


def check_route_release_verdict_signal_metric(value: str) -> RouteReleaseVerdictSignalMetric:
    if value in ROUTE_RELEASE_VERDICT_SIGNAL_METRIC_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_RELEASE_VERDICT_SIGNAL_METRIC_VALUES!r}")
