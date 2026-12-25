from typing import Literal

AITaskRolloutDecisionAction = Literal["promote", "stop"]

AI_TASK_ROLLOUT_DECISION_ACTION_VALUES: set[AITaskRolloutDecisionAction] = {
    "promote",
    "stop",
}


def check_ai_task_rollout_decision_action(value: str) -> AITaskRolloutDecisionAction:
    if value in AI_TASK_ROLLOUT_DECISION_ACTION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_TASK_ROLLOUT_DECISION_ACTION_VALUES!r}")
