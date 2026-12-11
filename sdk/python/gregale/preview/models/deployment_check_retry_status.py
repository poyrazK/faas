from typing import Literal

DeploymentCheckRetryStatus = Literal["accepted", "attempt_observed", "outcome_unknown", "planned", "rejected"]

DEPLOYMENT_CHECK_RETRY_STATUS_VALUES: set[DeploymentCheckRetryStatus] = {
    "accepted",
    "attempt_observed",
    "outcome_unknown",
    "planned",
    "rejected",
}


def check_deployment_check_retry_status(value: str) -> DeploymentCheckRetryStatus:
    if value in DEPLOYMENT_CHECK_RETRY_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_CHECK_RETRY_STATUS_VALUES!r}")
