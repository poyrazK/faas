from typing import Literal

ProjectReleaseActivationDiffMembership = Literal["complete", "partial"]

PROJECT_RELEASE_ACTIVATION_DIFF_MEMBERSHIP_VALUES: set[
    ProjectReleaseActivationDiffMembership
] = {
    "complete",
    "partial",
}


def check_project_release_activation_diff_membership(
    value: str,
) -> ProjectReleaseActivationDiffMembership:
    if value in PROJECT_RELEASE_ACTIVATION_DIFF_MEMBERSHIP_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_ACTIVATION_DIFF_MEMBERSHIP_VALUES!r}"
    )
