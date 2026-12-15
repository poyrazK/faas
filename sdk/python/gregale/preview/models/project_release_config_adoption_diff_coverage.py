from typing import Literal

ProjectReleaseConfigAdoptionDiffCoverage = Literal["complete", "unavailable"]

PROJECT_RELEASE_CONFIG_ADOPTION_DIFF_COVERAGE_VALUES: set[ProjectReleaseConfigAdoptionDiffCoverage] = {
    "complete",
    "unavailable",
}


def check_project_release_config_adoption_diff_coverage(value: str) -> ProjectReleaseConfigAdoptionDiffCoverage:
    if value in PROJECT_RELEASE_CONFIG_ADOPTION_DIFF_COVERAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_CONFIG_ADOPTION_DIFF_COVERAGE_VALUES!r}"
    )
