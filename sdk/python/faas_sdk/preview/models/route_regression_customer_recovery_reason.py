from typing import Literal

RouteRegressionCustomerRecoveryReason = Literal["grouping_changed", "window_unavailable"]

ROUTE_REGRESSION_CUSTOMER_RECOVERY_REASON_VALUES: set[RouteRegressionCustomerRecoveryReason] = {
    "grouping_changed",
    "window_unavailable",
}


def check_route_regression_customer_recovery_reason(value: str) -> RouteRegressionCustomerRecoveryReason:
    if value in ROUTE_REGRESSION_CUSTOMER_RECOVERY_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_REGRESSION_CUSTOMER_RECOVERY_REASON_VALUES!r}")
