from typing import Literal

RouteRegressionCustomerSummaryGroupBy = Literal["consumer", "tenant"]

ROUTE_REGRESSION_CUSTOMER_SUMMARY_GROUP_BY_VALUES: set[RouteRegressionCustomerSummaryGroupBy] = {
    "consumer",
    "tenant",
}


def check_route_regression_customer_summary_group_by(value: str) -> RouteRegressionCustomerSummaryGroupBy:
    if value in ROUTE_REGRESSION_CUSTOMER_SUMMARY_GROUP_BY_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {ROUTE_REGRESSION_CUSTOMER_SUMMARY_GROUP_BY_VALUES!r}"
    )
