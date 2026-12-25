from typing import Literal

AITaskRecommendationAction = Literal["keep_control", "suggest_candidate"]

AI_TASK_RECOMMENDATION_ACTION_VALUES: set[AITaskRecommendationAction] = {
    "keep_control",
    "suggest_candidate",
}


def check_ai_task_recommendation_action(value: str) -> AITaskRecommendationAction:
    if value in AI_TASK_RECOMMENDATION_ACTION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_TASK_RECOMMENDATION_ACTION_VALUES!r}")
