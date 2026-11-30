from typing import Literal

RegressionImpactRouteMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "OTHER", "PATCH", "POST", "PUT"]

REGRESSION_IMPACT_ROUTE_METHOD_VALUES: set[RegressionImpactRouteMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "OTHER",
    "PATCH",
    "POST",
    "PUT",
}


def check_regression_impact_route_method(value: str) -> RegressionImpactRouteMethod:
    if value in REGRESSION_IMPACT_ROUTE_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {REGRESSION_IMPACT_ROUTE_METHOD_VALUES!r}")
