from typing import Literal

RegressionImpactRouteStatus = Literal["incomplete_telemetry", "insufficient_baseline", "regression", "uncertain"]

REGRESSION_IMPACT_ROUTE_STATUS_VALUES: set[RegressionImpactRouteStatus] = {
    "incomplete_telemetry",
    "insufficient_baseline",
    "regression",
    "uncertain",
}


def check_regression_impact_route_status(value: str) -> RegressionImpactRouteStatus:
    if value in REGRESSION_IMPACT_ROUTE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {REGRESSION_IMPACT_ROUTE_STATUS_VALUES!r}")
