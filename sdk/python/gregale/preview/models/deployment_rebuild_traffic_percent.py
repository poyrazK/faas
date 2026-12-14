from typing import Literal

DeploymentRebuildTrafficPercent = Literal[0]

DEPLOYMENT_REBUILD_TRAFFIC_PERCENT_VALUES: set[DeploymentRebuildTrafficPercent] = {
    0,
}


def check_deployment_rebuild_traffic_percent(value: int) -> DeploymentRebuildTrafficPercent:
    if value in DEPLOYMENT_REBUILD_TRAFFIC_PERCENT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_REBUILD_TRAFFIC_PERCENT_VALUES!r}")
