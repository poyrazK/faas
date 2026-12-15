from typing import Literal

ReleaseDiffBaselineSource = Literal[
    "explicit_pair", "inferred_from_history", "recorded_at_first_traffic", "recorded_at_project_activation"
]

RELEASE_DIFF_BASELINE_SOURCE_VALUES: set[ReleaseDiffBaselineSource] = {
    "explicit_pair",
    "inferred_from_history",
    "recorded_at_first_traffic",
    "recorded_at_project_activation",
}


def check_release_diff_baseline_source(value: str) -> ReleaseDiffBaselineSource:
    if value in RELEASE_DIFF_BASELINE_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_BASELINE_SOURCE_VALUES!r}")
