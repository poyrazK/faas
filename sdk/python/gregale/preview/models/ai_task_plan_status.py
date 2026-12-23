from typing import Literal

AITaskPlanStatus = Literal[
    "above_cap", "beyond_window", "completion_assumption", "impossible_threshold", "in_reach", "short_sample"
]

AI_TASK_PLAN_STATUS_VALUES: set[AITaskPlanStatus] = {
    "above_cap",
    "beyond_window",
    "completion_assumption",
    "impossible_threshold",
    "in_reach",
    "short_sample",
}


def check_ai_task_plan_status(value: str) -> AITaskPlanStatus:
    if value in AI_TASK_PLAN_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_TASK_PLAN_STATUS_VALUES!r}")
