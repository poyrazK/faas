from typing import Literal

AITaskGroupArm = Literal["candidate", "control"]

AI_TASK_GROUP_ARM_VALUES: set[AITaskGroupArm] = {
    "candidate",
    "control",
}


def check_ai_task_group_arm(value: str) -> AITaskGroupArm:
    if value in AI_TASK_GROUP_ARM_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_TASK_GROUP_ARM_VALUES!r}")
