from typing import Literal

AITaskOutcomeStatus = Literal["completed", "failed"]

AI_TASK_OUTCOME_STATUS_VALUES: set[AITaskOutcomeStatus] = {
    "completed",
    "failed",
}


def check_ai_task_outcome_status(value: str) -> AITaskOutcomeStatus:
    if value in AI_TASK_OUTCOME_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_TASK_OUTCOME_STATUS_VALUES!r}")
