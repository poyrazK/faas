from typing import Literal

RouteReleaseVerdictStatus = Literal["regressed", "unknown", "within_policy"]

ROUTE_RELEASE_VERDICT_STATUS_VALUES: set[RouteReleaseVerdictStatus] = {
    "regressed",
    "unknown",
    "within_policy",
}


def check_route_release_verdict_status(value: str) -> RouteReleaseVerdictStatus:
    if value in ROUTE_RELEASE_VERDICT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_RELEASE_VERDICT_STATUS_VALUES!r}")
