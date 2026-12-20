from typing import Literal

AITaskRolloutState = Literal["promoted", "running", "stopped"]

AI_TASK_ROLLOUT_STATE_VALUES: set[AITaskRolloutState] = {
    "promoted",
    "running",
    "stopped",
}


def check_ai_task_rollout_state(value: str) -> AITaskRolloutState:
    if value in AI_TASK_ROLLOUT_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_TASK_ROLLOUT_STATE_VALUES!r}")
