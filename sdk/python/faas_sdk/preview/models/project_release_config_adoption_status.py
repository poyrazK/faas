from typing import Literal

ProjectReleaseConfigAdoptionStatus = Literal[
    "inactive_release", "observed", "unavailable"
]

PROJECT_RELEASE_CONFIG_ADOPTION_STATUS_VALUES: set[
    ProjectReleaseConfigAdoptionStatus
] = {
    "inactive_release",
    "observed",
    "unavailable",
}


def check_project_release_config_adoption_status(
    value: str,
) -> ProjectReleaseConfigAdoptionStatus:
    if value in PROJECT_RELEASE_CONFIG_ADOPTION_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_CONFIG_ADOPTION_STATUS_VALUES!r}"
    )
