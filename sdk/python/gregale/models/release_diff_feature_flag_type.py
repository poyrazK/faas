from typing import Literal

ReleaseDiffFeatureFlagType = Literal["boolean", "variant"]

RELEASE_DIFF_FEATURE_FLAG_TYPE_VALUES: set[ReleaseDiffFeatureFlagType] = {
    "boolean",
    "variant",
}


def check_release_diff_feature_flag_type(value: str) -> ReleaseDiffFeatureFlagType:
    if value in RELEASE_DIFF_FEATURE_FLAG_TYPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_FEATURE_FLAG_TYPE_VALUES!r}")
