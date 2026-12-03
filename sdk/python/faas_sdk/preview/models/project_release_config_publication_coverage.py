from typing import Literal

ProjectReleaseConfigPublicationCoverage = Literal["complete", "unavailable"]

PROJECT_RELEASE_CONFIG_PUBLICATION_COVERAGE_VALUES: set[
    ProjectReleaseConfigPublicationCoverage
] = {
    "complete",
    "unavailable",
}


def check_project_release_config_publication_coverage(
    value: str,
) -> ProjectReleaseConfigPublicationCoverage:
    if value in PROJECT_RELEASE_CONFIG_PUBLICATION_COVERAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_CONFIG_PUBLICATION_COVERAGE_VALUES!r}"
    )
