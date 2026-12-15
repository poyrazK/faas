from typing import Literal

ReleaseDiffRoutePolicyStatus = Literal["complete", "partial", "unavailable"]

RELEASE_DIFF_ROUTE_POLICY_STATUS_VALUES: set[ReleaseDiffRoutePolicyStatus] = {
    "complete",
    "partial",
    "unavailable",
}


def check_release_diff_route_policy_status(value: str) -> ReleaseDiffRoutePolicyStatus:
    if value in RELEASE_DIFF_ROUTE_POLICY_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_ROUTE_POLICY_STATUS_VALUES!r}")
