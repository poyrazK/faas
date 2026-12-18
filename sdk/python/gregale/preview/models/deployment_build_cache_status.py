from typing import Literal

DeploymentBuildCacheStatus = Literal["bypassed", "hit", "invalidated", "miss"]

DEPLOYMENT_BUILD_CACHE_STATUS_VALUES: set[DeploymentBuildCacheStatus] = {
    "bypassed",
    "hit",
    "invalidated",
    "miss",
}


def check_deployment_build_cache_status(value: str) -> DeploymentBuildCacheStatus:
    if value in DEPLOYMENT_BUILD_CACHE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_BUILD_CACHE_STATUS_VALUES!r}")
