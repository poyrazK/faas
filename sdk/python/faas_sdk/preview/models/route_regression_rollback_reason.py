from typing import Literal

RouteRegressionRollbackReason = Literal[
    "cutover_unavailable",
    "incomplete_telemetry",
    "insufficient_requests",
    "route_budget_changed",
    "sample_limited",
    "serving_release_changed",
    "uncertain_breach_count",
]

ROUTE_REGRESSION_ROLLBACK_REASON_VALUES: set[RouteRegressionRollbackReason] = {
    "cutover_unavailable",
    "incomplete_telemetry",
    "insufficient_requests",
    "route_budget_changed",
    "sample_limited",
    "serving_release_changed",
    "uncertain_breach_count",
}


def check_route_regression_rollback_reason(value: str) -> RouteRegressionRollbackReason:
    if value in ROUTE_REGRESSION_ROLLBACK_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_REGRESSION_ROLLBACK_REASON_VALUES!r}")
