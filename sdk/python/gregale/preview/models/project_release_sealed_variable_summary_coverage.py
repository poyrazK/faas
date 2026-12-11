from typing import Literal

ProjectReleaseSealedVariableSummaryCoverage = Literal["complete", "partial", "unavailable"]

PROJECT_RELEASE_SEALED_VARIABLE_SUMMARY_COVERAGE_VALUES: set[ProjectReleaseSealedVariableSummaryCoverage] = {
    "complete",
    "partial",
    "unavailable",
}


def check_project_release_sealed_variable_summary_coverage(value: str) -> ProjectReleaseSealedVariableSummaryCoverage:
    if value in PROJECT_RELEASE_SEALED_VARIABLE_SUMMARY_COVERAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_SEALED_VARIABLE_SUMMARY_COVERAGE_VALUES!r}"
    )
