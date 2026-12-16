from typing import Literal

DeploymentRebuildCacheMode = Literal["bypass", "reuse"]

DEPLOYMENT_REBUILD_CACHE_MODE_VALUES: set[DeploymentRebuildCacheMode] = {
    "bypass",
    "reuse",
}


def check_deployment_rebuild_cache_mode(value: str) -> DeploymentRebuildCacheMode:
    if value in DEPLOYMENT_REBUILD_CACHE_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_REBUILD_CACHE_MODE_VALUES!r}")
