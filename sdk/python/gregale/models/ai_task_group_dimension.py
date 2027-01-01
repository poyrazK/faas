from typing import Literal

AITaskGroupDimension = Literal["deployment", "model", "prompt_version"]

AI_TASK_GROUP_DIMENSION_VALUES: set[AITaskGroupDimension] = {
    "deployment",
    "model",
    "prompt_version",
}


def check_ai_task_group_dimension(value: str) -> AITaskGroupDimension:
    if value in AI_TASK_GROUP_DIMENSION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_TASK_GROUP_DIMENSION_VALUES!r}")
