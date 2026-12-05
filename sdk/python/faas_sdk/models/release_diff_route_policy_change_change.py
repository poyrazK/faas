from typing import Literal

ReleaseDiffRoutePolicyChangeChange = Literal["added", "changed", "removed"]

RELEASE_DIFF_ROUTE_POLICY_CHANGE_CHANGE_VALUES: set[ReleaseDiffRoutePolicyChangeChange] = {
    "added",
    "changed",
    "removed",
}


def check_release_diff_route_policy_change_change(value: str) -> ReleaseDiffRoutePolicyChangeChange:
    if value in RELEASE_DIFF_ROUTE_POLICY_CHANGE_CHANGE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_ROUTE_POLICY_CHANGE_CHANGE_VALUES!r}")
