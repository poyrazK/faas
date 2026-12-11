from typing import Literal

CanaryImpactRouteStatus = Literal["increase", "insufficient_samples", "no_increase", "uncertain"]

CANARY_IMPACT_ROUTE_STATUS_VALUES: set[CanaryImpactRouteStatus] = {
    "increase",
    "insufficient_samples",
    "no_increase",
    "uncertain",
}


def check_canary_impact_route_status(value: str) -> CanaryImpactRouteStatus:
    if value in CANARY_IMPACT_ROUTE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CANARY_IMPACT_ROUTE_STATUS_VALUES!r}")
