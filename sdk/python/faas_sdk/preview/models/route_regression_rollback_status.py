from typing import Literal

RouteRegressionRollbackStatus = Literal["inconclusive", "recovered", "still_regressed", "waiting"]

ROUTE_REGRESSION_ROLLBACK_STATUS_VALUES: set[RouteRegressionRollbackStatus] = {
    "inconclusive",
    "recovered",
    "still_regressed",
    "waiting",
}


def check_route_regression_rollback_status(value: str) -> RouteRegressionRollbackStatus:
    if value in ROUTE_REGRESSION_ROLLBACK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_REGRESSION_ROLLBACK_STATUS_VALUES!r}")
