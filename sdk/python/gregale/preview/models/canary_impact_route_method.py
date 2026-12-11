from typing import Literal

CanaryImpactRouteMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"]

CANARY_IMPACT_ROUTE_METHOD_VALUES: set[CanaryImpactRouteMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "PATCH",
    "POST",
    "PUT",
}


def check_canary_impact_route_method(value: str) -> CanaryImpactRouteMethod:
    if value in CANARY_IMPACT_ROUTE_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CANARY_IMPACT_ROUTE_METHOD_VALUES!r}")
