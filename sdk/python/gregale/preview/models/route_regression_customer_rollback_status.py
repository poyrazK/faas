from typing import Literal

RouteRegressionCustomerRollbackStatus = Literal["recovered", "still_affected", "unverified"]

ROUTE_REGRESSION_CUSTOMER_ROLLBACK_STATUS_VALUES: set[RouteRegressionCustomerRollbackStatus] = {
    "recovered",
    "still_affected",
    "unverified",
}


def check_route_regression_customer_rollback_status(value: str) -> RouteRegressionCustomerRollbackStatus:
    if value in ROUTE_REGRESSION_CUSTOMER_ROLLBACK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_REGRESSION_CUSTOMER_ROLLBACK_STATUS_VALUES!r}")
