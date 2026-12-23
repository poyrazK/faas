from typing import Literal

AITaskQualityProjectionBreakEvenStatus = Literal[
    "above_completions", "already_cheaper", "free_control", "more_passes", "unknown"
]

AI_TASK_QUALITY_PROJECTION_BREAK_EVEN_STATUS_VALUES: set[AITaskQualityProjectionBreakEvenStatus] = {
    "above_completions",
    "already_cheaper",
    "free_control",
    "more_passes",
    "unknown",
}


def check_ai_task_quality_projection_break_even_status(value: str) -> AITaskQualityProjectionBreakEvenStatus:
    if value in AI_TASK_QUALITY_PROJECTION_BREAK_EVEN_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {AI_TASK_QUALITY_PROJECTION_BREAK_EVEN_STATUS_VALUES!r}"
    )
