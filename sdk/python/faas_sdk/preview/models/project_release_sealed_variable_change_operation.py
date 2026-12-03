from typing import Literal

ProjectReleaseSealedVariableChangeOperation = Literal["added", "removed", "rotated"]

PROJECT_RELEASE_SEALED_VARIABLE_CHANGE_OPERATION_VALUES: set[
    ProjectReleaseSealedVariableChangeOperation
] = {
    "added",
    "removed",
    "rotated",
}


def check_project_release_sealed_variable_change_operation(
    value: str,
) -> ProjectReleaseSealedVariableChangeOperation:
    if value in PROJECT_RELEASE_SEALED_VARIABLE_CHANGE_OPERATION_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_SEALED_VARIABLE_CHANGE_OPERATION_VALUES!r}"
    )
