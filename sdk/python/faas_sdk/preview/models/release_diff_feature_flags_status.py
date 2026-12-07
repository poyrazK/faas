from typing import Literal

ReleaseDiffFeatureFlagsStatus = Literal["complete", "unavailable"]

RELEASE_DIFF_FEATURE_FLAGS_STATUS_VALUES: set[ReleaseDiffFeatureFlagsStatus] = {
    "complete",
    "unavailable",
}


def check_release_diff_feature_flags_status(value: str) -> ReleaseDiffFeatureFlagsStatus:
    if value in RELEASE_DIFF_FEATURE_FLAGS_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_FEATURE_FLAGS_STATUS_VALUES!r}")
