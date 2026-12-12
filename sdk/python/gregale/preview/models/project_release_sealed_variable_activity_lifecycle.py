from typing import Literal

ProjectReleaseSealedVariableActivityLifecycle = Literal["added", "added_then_removed", "removed", "removed_then_added"]

PROJECT_RELEASE_SEALED_VARIABLE_ACTIVITY_LIFECYCLE_VALUES: set[ProjectReleaseSealedVariableActivityLifecycle] = {
    "added",
    "added_then_removed",
    "removed",
    "removed_then_added",
}


def check_project_release_sealed_variable_activity_lifecycle(
    value: str,
) -> ProjectReleaseSealedVariableActivityLifecycle:
    if value in PROJECT_RELEASE_SEALED_VARIABLE_ACTIVITY_LIFECYCLE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_SEALED_VARIABLE_ACTIVITY_LIFECYCLE_VALUES!r}"
    )
