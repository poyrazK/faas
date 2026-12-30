from typing import Literal

PlanProjectReleaseStartEnvironment = Literal["production"]

PLAN_PROJECT_RELEASE_START_ENVIRONMENT_VALUES: set[PlanProjectReleaseStartEnvironment] = {
    "production",
}


def check_plan_project_release_start_environment(value: str) -> PlanProjectReleaseStartEnvironment:
    if value in PLAN_PROJECT_RELEASE_START_ENVIRONMENT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PLAN_PROJECT_RELEASE_START_ENVIRONMENT_VALUES!r}")
