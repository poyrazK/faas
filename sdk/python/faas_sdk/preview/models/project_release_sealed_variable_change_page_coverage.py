from typing import Literal

ProjectReleaseSealedVariableChangePageCoverage = Literal[
    "complete", "partial", "unavailable"
]

PROJECT_RELEASE_SEALED_VARIABLE_CHANGE_PAGE_COVERAGE_VALUES: set[
    ProjectReleaseSealedVariableChangePageCoverage
] = {
    "complete",
    "partial",
    "unavailable",
}


def check_project_release_sealed_variable_change_page_coverage(
    value: str,
) -> ProjectReleaseSealedVariableChangePageCoverage:
    if value in PROJECT_RELEASE_SEALED_VARIABLE_CHANGE_PAGE_COVERAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_SEALED_VARIABLE_CHANGE_PAGE_COVERAGE_VALUES!r}"
    )
