from typing import Literal

DeploymentStageStateRebuildCacheMode = Literal["bypass", "reuse"]

DEPLOYMENT_STAGE_STATE_REBUILD_CACHE_MODE_VALUES: set[DeploymentStageStateRebuildCacheMode] = {
    "bypass",
    "reuse",
}


def check_deployment_stage_state_rebuild_cache_mode(value: str) -> DeploymentStageStateRebuildCacheMode:
    if value in DEPLOYMENT_STAGE_STATE_REBUILD_CACHE_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_STAGE_STATE_REBUILD_CACHE_MODE_VALUES!r}")
