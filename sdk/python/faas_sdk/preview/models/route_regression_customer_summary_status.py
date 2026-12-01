from typing import Literal

RouteRegressionCustomerSummaryStatus = Literal["available", "unavailable"]

ROUTE_REGRESSION_CUSTOMER_SUMMARY_STATUS_VALUES: set[RouteRegressionCustomerSummaryStatus] = {
    "available",
    "unavailable",
}


def check_route_regression_customer_summary_status(value: str) -> RouteRegressionCustomerSummaryStatus:
    if value in ROUTE_REGRESSION_CUSTOMER_SUMMARY_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_REGRESSION_CUSTOMER_SUMMARY_STATUS_VALUES!r}")
