from typing import Literal

ProjectReleaseEnvironmentConfigChangeKind = Literal["added", "changed", "removed"]

PROJECT_RELEASE_ENVIRONMENT_CONFIG_CHANGE_KIND_VALUES: set[
    ProjectReleaseEnvironmentConfigChangeKind
] = {
    "added",
    "changed",
    "removed",
}


def check_project_release_environment_config_change_kind(
    value: str,
) -> ProjectReleaseEnvironmentConfigChangeKind:
    if value in PROJECT_RELEASE_ENVIRONMENT_CONFIG_CHANGE_KIND_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_ENVIRONMENT_CONFIG_CHANGE_KIND_VALUES!r}"
    )
