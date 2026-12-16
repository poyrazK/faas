from typing import Literal

ProjectReleaseGatewayPolicyDiffCoverage = Literal["complete", "partial", "unavailable"]

PROJECT_RELEASE_GATEWAY_POLICY_DIFF_COVERAGE_VALUES: set[ProjectReleaseGatewayPolicyDiffCoverage] = {
    "complete",
    "partial",
    "unavailable",
}


def check_project_release_gateway_policy_diff_coverage(value: str) -> ProjectReleaseGatewayPolicyDiffCoverage:
    if value in PROJECT_RELEASE_GATEWAY_POLICY_DIFF_COVERAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_GATEWAY_POLICY_DIFF_COVERAGE_VALUES!r}"
    )
