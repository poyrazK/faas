from typing import Literal

RouteHealthCanaryImpactRouteStatus = Literal["increase", "insufficient_samples", "no_increase", "uncertain"]

ROUTE_HEALTH_CANARY_IMPACT_ROUTE_STATUS_VALUES: set[RouteHealthCanaryImpactRouteStatus] = {
    "increase",
    "insufficient_samples",
    "no_increase",
    "uncertain",
}


def check_route_health_canary_impact_route_status(value: str) -> RouteHealthCanaryImpactRouteStatus:
    if value in ROUTE_HEALTH_CANARY_IMPACT_ROUTE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_HEALTH_CANARY_IMPACT_ROUTE_STATUS_VALUES!r}")
