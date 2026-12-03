from typing import Literal

ProjectReleaseActivationChangeChange = Literal["added", "changed", "removed"]

PROJECT_RELEASE_ACTIVATION_CHANGE_CHANGE_VALUES: set[
    ProjectReleaseActivationChangeChange
] = {
    "added",
    "changed",
    "removed",
}


def check_project_release_activation_change_change(
    value: str,
) -> ProjectReleaseActivationChangeChange:
    if value in PROJECT_RELEASE_ACTIVATION_CHANGE_CHANGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_ACTIVATION_CHANGE_CHANGE_VALUES!r}"
    )
