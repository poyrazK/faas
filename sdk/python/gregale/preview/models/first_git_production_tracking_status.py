from typing import Literal

FirstGitProductionTrackingStatus = Literal["review_required", "tracking"]

FIRST_GIT_PRODUCTION_TRACKING_STATUS_VALUES: set[FirstGitProductionTrackingStatus] = {
    "review_required",
    "tracking",
}


def check_first_git_production_tracking_status(value: str) -> FirstGitProductionTrackingStatus:
    if value in FIRST_GIT_PRODUCTION_TRACKING_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {FIRST_GIT_PRODUCTION_TRACKING_STATUS_VALUES!r}")
