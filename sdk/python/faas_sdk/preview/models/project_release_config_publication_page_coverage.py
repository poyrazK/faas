from typing import Literal

ProjectReleaseConfigPublicationPageCoverage = Literal[
    "complete", "partial", "unavailable"
]

PROJECT_RELEASE_CONFIG_PUBLICATION_PAGE_COVERAGE_VALUES: set[
    ProjectReleaseConfigPublicationPageCoverage
] = {
    "complete",
    "partial",
    "unavailable",
}


def check_project_release_config_publication_page_coverage(
    value: str,
) -> ProjectReleaseConfigPublicationPageCoverage:
    if value in PROJECT_RELEASE_CONFIG_PUBLICATION_PAGE_COVERAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_CONFIG_PUBLICATION_PAGE_COVERAGE_VALUES!r}"
    )
