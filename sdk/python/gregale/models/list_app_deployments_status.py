from typing import Literal

ListAppDeploymentsStatus = Literal[
    "building", "built", "cancelled", "failed", "imaging", "live", "pending", "snapshotting", "superseded"
]

LIST_APP_DEPLOYMENTS_STATUS_VALUES: set[ListAppDeploymentsStatus] = {
    "building",
    "built",
    "cancelled",
    "failed",
    "imaging",
    "live",
    "pending",
    "snapshotting",
    "superseded",
}


def check_list_app_deployments_status(value: str) -> ListAppDeploymentsStatus:
    if value in LIST_APP_DEPLOYMENTS_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_APP_DEPLOYMENTS_STATUS_VALUES!r}")
