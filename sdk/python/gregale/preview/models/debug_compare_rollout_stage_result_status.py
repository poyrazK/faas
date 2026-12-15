from typing import Literal

DebugCompareRolloutStageResultStatus = Literal[
    "available",
    "history_unavailable",
    "insufficient_samples",
    "no_complete_minutes",
    "outside_retention",
    "settling",
    "stage_unavailable",
]

DEBUG_COMPARE_ROLLOUT_STAGE_RESULT_STATUS_VALUES: set[DebugCompareRolloutStageResultStatus] = {
    "available",
    "history_unavailable",
    "insufficient_samples",
    "no_complete_minutes",
    "outside_retention",
    "settling",
    "stage_unavailable",
}


def check_debug_compare_rollout_stage_result_status(value: str) -> DebugCompareRolloutStageResultStatus:
    if value in DEBUG_COMPARE_ROLLOUT_STAGE_RESULT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEBUG_COMPARE_ROLLOUT_STAGE_RESULT_STATUS_VALUES!r}")
