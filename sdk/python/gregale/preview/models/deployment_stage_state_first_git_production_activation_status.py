from typing import Literal

DeploymentStageStateFirstGitProductionActivationStatus = Literal["pending", "superseded", "verified", "withdrawn"]

DEPLOYMENT_STAGE_STATE_FIRST_GIT_PRODUCTION_ACTIVATION_STATUS_VALUES: set[
    DeploymentStageStateFirstGitProductionActivationStatus
] = {
    "pending",
    "superseded",
    "verified",
    "withdrawn",
}


def check_deployment_stage_state_first_git_production_activation_status(
    value: str,
) -> DeploymentStageStateFirstGitProductionActivationStatus:
    if value in DEPLOYMENT_STAGE_STATE_FIRST_GIT_PRODUCTION_ACTIVATION_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_STAGE_STATE_FIRST_GIT_PRODUCTION_ACTIVATION_STATUS_VALUES!r}"
    )
