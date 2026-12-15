from typing import Literal

ProjectReleaseGatewayRolloutStatus = Literal["observed", "unavailable"]

PROJECT_RELEASE_GATEWAY_ROLLOUT_STATUS_VALUES: set[ProjectReleaseGatewayRolloutStatus] = {
    "observed",
    "unavailable",
}


def check_project_release_gateway_rollout_status(value: str) -> ProjectReleaseGatewayRolloutStatus:
    if value in PROJECT_RELEASE_GATEWAY_ROLLOUT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_GATEWAY_ROLLOUT_STATUS_VALUES!r}")
