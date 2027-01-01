from typing import Literal

StartProjectReleaseEnvironment = Literal["production"]

START_PROJECT_RELEASE_ENVIRONMENT_VALUES: set[StartProjectReleaseEnvironment] = {
    "production",
}


def check_start_project_release_environment(value: str) -> StartProjectReleaseEnvironment:
    if value in START_PROJECT_RELEASE_ENVIRONMENT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {START_PROJECT_RELEASE_ENVIRONMENT_VALUES!r}")
