from typing import Literal

ProjectReleaseSealedVariableActivityLatestOperation = Literal["added", "removed", "rotated"]

PROJECT_RELEASE_SEALED_VARIABLE_ACTIVITY_LATEST_OPERATION_VALUES: set[
    ProjectReleaseSealedVariableActivityLatestOperation
] = {
    "added",
    "removed",
    "rotated",
}


def check_project_release_sealed_variable_activity_latest_operation(
    value: str,
) -> ProjectReleaseSealedVariableActivityLatestOperation:
    if value in PROJECT_RELEASE_SEALED_VARIABLE_ACTIVITY_LATEST_OPERATION_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_SEALED_VARIABLE_ACTIVITY_LATEST_OPERATION_VALUES!r}"
    )
