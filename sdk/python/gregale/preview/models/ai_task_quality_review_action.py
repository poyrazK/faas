from typing import Literal

AITaskQualityReviewAction = Literal["inconclusive", "keep_control", "suggest_candidate"]

AI_TASK_QUALITY_REVIEW_ACTION_VALUES: set[AITaskQualityReviewAction] = {
    "inconclusive",
    "keep_control",
    "suggest_candidate",
}


def check_ai_task_quality_review_action(value: str) -> AITaskQualityReviewAction:
    if value in AI_TASK_QUALITY_REVIEW_ACTION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_TASK_QUALITY_REVIEW_ACTION_VALUES!r}")
