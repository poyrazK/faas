from typing import Literal

PreviewTaskResultResult = Literal["broken", "not_tested", "worked"]

PREVIEW_TASK_RESULT_RESULT_VALUES: set[PreviewTaskResultResult] = {
    "broken",
    "not_tested",
    "worked",
}


def check_preview_task_result_result(value: str) -> PreviewTaskResultResult:
    if value in PREVIEW_TASK_RESULT_RESULT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_TASK_RESULT_RESULT_VALUES!r}")
