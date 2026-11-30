from typing import Literal

RouteRegressionRollbackCheckStatus = Literal["inconclusive", "recovered", "still_regressed", "waiting"]

ROUTE_REGRESSION_ROLLBACK_CHECK_STATUS_VALUES: set[RouteRegressionRollbackCheckStatus] = {
    "inconclusive",
    "recovered",
    "still_regressed",
    "waiting",
}


def check_route_regression_rollback_check_status(value: str) -> RouteRegressionRollbackCheckStatus:
    if value in ROUTE_REGRESSION_ROLLBACK_CHECK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_REGRESSION_ROLLBACK_CHECK_STATUS_VALUES!r}")
