from typing import Literal

DeploymentRebuildBuildCacheStatus = Literal["bypassed", "hit", "invalidated", "miss"]

DEPLOYMENT_REBUILD_BUILD_CACHE_STATUS_VALUES: set[DeploymentRebuildBuildCacheStatus] = {
    "bypassed",
    "hit",
    "invalidated",
    "miss",
}


def check_deployment_rebuild_build_cache_status(value: str) -> DeploymentRebuildBuildCacheStatus:
    if value in DEPLOYMENT_REBUILD_BUILD_CACHE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_REBUILD_BUILD_CACHE_STATUS_VALUES!r}")
