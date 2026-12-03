from typing import Literal

ProjectReleaseFlagPublicationPageCoverage = Literal[
    "complete", "partial", "unavailable"
]

PROJECT_RELEASE_FLAG_PUBLICATION_PAGE_COVERAGE_VALUES: set[
    ProjectReleaseFlagPublicationPageCoverage
] = {
    "complete",
    "partial",
    "unavailable",
}


def check_project_release_flag_publication_page_coverage(
    value: str,
) -> ProjectReleaseFlagPublicationPageCoverage:
    if value in PROJECT_RELEASE_FLAG_PUBLICATION_PAGE_COVERAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_FLAG_PUBLICATION_PAGE_COVERAGE_VALUES!r}"
    )
