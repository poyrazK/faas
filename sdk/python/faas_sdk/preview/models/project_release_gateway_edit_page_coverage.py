from typing import Literal

ProjectReleaseGatewayEditPageCoverage = Literal["complete", "partial", "unavailable"]

PROJECT_RELEASE_GATEWAY_EDIT_PAGE_COVERAGE_VALUES: set[
    ProjectReleaseGatewayEditPageCoverage
] = {
    "complete",
    "partial",
    "unavailable",
}


def check_project_release_gateway_edit_page_coverage(
    value: str,
) -> ProjectReleaseGatewayEditPageCoverage:
    if value in PROJECT_RELEASE_GATEWAY_EDIT_PAGE_COVERAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_GATEWAY_EDIT_PAGE_COVERAGE_VALUES!r}"
    )
