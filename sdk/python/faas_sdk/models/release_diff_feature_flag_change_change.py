from typing import Literal

ReleaseDiffFeatureFlagChangeChange = Literal["added", "changed", "removed"]

RELEASE_DIFF_FEATURE_FLAG_CHANGE_CHANGE_VALUES: set[ReleaseDiffFeatureFlagChangeChange] = {
    "added",
    "changed",
    "removed",
}


def check_release_diff_feature_flag_change_change(value: str) -> ReleaseDiffFeatureFlagChangeChange:
    if value in RELEASE_DIFF_FEATURE_FLAG_CHANGE_CHANGE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_FEATURE_FLAG_CHANGE_CHANGE_VALUES!r}")
