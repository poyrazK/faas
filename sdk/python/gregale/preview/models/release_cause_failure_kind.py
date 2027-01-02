from typing import Literal

ReleaseCauseFailureKind = Literal["error", "failing_route", "slow_route"]

RELEASE_CAUSE_FAILURE_KIND_VALUES: set[ReleaseCauseFailureKind] = {
    "error",
    "failing_route",
    "slow_route",
}


def check_release_cause_failure_kind(value: str) -> ReleaseCauseFailureKind:
    if value in RELEASE_CAUSE_FAILURE_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_CAUSE_FAILURE_KIND_VALUES!r}")
