from typing import Literal

RouteReleaseVerdictSignalStatus = Literal["regressed", "unknown", "within_policy"]

ROUTE_RELEASE_VERDICT_SIGNAL_STATUS_VALUES: set[RouteReleaseVerdictSignalStatus] = {
    "regressed",
    "unknown",
    "within_policy",
}


def check_route_release_verdict_signal_status(value: str) -> RouteReleaseVerdictSignalStatus:
    if value in ROUTE_RELEASE_VERDICT_SIGNAL_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_RELEASE_VERDICT_SIGNAL_STATUS_VALUES!r}")
