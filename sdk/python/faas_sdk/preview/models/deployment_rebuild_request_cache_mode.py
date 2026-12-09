from typing import Literal

DeploymentRebuildRequestCacheMode = Literal["bypass", "reuse"]

DEPLOYMENT_REBUILD_REQUEST_CACHE_MODE_VALUES: set[DeploymentRebuildRequestCacheMode] = {
    "bypass",
    "reuse",
}


def check_deployment_rebuild_request_cache_mode(value: str) -> DeploymentRebuildRequestCacheMode:
    if value in DEPLOYMENT_REBUILD_REQUEST_CACHE_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_REBUILD_REQUEST_CACHE_MODE_VALUES!r}")
