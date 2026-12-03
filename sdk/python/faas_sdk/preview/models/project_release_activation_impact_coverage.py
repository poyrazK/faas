from typing import Literal

ProjectReleaseActivationImpactCoverage = Literal["complete", "partial", "unavailable"]

PROJECT_RELEASE_ACTIVATION_IMPACT_COVERAGE_VALUES: set[
    ProjectReleaseActivationImpactCoverage
] = {
    "complete",
    "partial",
    "unavailable",
}


def check_project_release_activation_impact_coverage(
    value: str,
) -> ProjectReleaseActivationImpactCoverage:
    if value in PROJECT_RELEASE_ACTIVATION_IMPACT_COVERAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_ACTIVATION_IMPACT_COVERAGE_VALUES!r}"
    )
