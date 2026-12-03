from typing import Literal

ProjectReleaseEnvironmentConfigDiffCoverage = Literal["complete", "unavailable"]

PROJECT_RELEASE_ENVIRONMENT_CONFIG_DIFF_COVERAGE_VALUES: set[
    ProjectReleaseEnvironmentConfigDiffCoverage
] = {
    "complete",
    "unavailable",
}


def check_project_release_environment_config_diff_coverage(
    value: str,
) -> ProjectReleaseEnvironmentConfigDiffCoverage:
    if value in PROJECT_RELEASE_ENVIRONMENT_CONFIG_DIFF_COVERAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_ENVIRONMENT_CONFIG_DIFF_COVERAGE_VALUES!r}"
    )
