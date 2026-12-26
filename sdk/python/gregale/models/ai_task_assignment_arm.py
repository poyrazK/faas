from typing import Literal

AITaskAssignmentArm = Literal["candidate", "control"]

AI_TASK_ASSIGNMENT_ARM_VALUES: set[AITaskAssignmentArm] = {
    "candidate",
    "control",
}


def check_ai_task_assignment_arm(value: str) -> AITaskAssignmentArm:
    if value in AI_TASK_ASSIGNMENT_ARM_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_TASK_ASSIGNMENT_ARM_VALUES!r}")
