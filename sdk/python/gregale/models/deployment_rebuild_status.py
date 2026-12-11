from typing import Literal

DeploymentRebuildStatus = Literal["accepted", "expired", "planned", "resume_available", "submitting"]

DEPLOYMENT_REBUILD_STATUS_VALUES: set[DeploymentRebuildStatus] = {
    "accepted",
    "expired",
    "planned",
    "resume_available",
    "submitting",
}


def check_deployment_rebuild_status(value: str) -> DeploymentRebuildStatus:
    if value in DEPLOYMENT_REBUILD_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_REBUILD_STATUS_VALUES!r}")
