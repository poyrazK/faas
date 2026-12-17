from typing import Literal

DeploymentBuildCacheReason = Literal[
    "builder_changed",
    "builder_unavailable",
    "cache_unavailable",
    "clean_rebuild",
    "entry_invalid",
    "entry_missing",
    "exact_match",
    "lease_failed",
    "origin_unverified",
    "recipe_changed",
    "reuse_unavailable",
    "source_changed",
    "source_maps_invalid",
]

DEPLOYMENT_BUILD_CACHE_REASON_VALUES: set[DeploymentBuildCacheReason] = {
    "builder_changed",
    "builder_unavailable",
    "cache_unavailable",
    "clean_rebuild",
    "entry_invalid",
    "entry_missing",
    "exact_match",
    "lease_failed",
    "origin_unverified",
    "recipe_changed",
    "reuse_unavailable",
    "source_changed",
    "source_maps_invalid",
}


def check_deployment_build_cache_reason(value: str) -> DeploymentBuildCacheReason:
    if value in DEPLOYMENT_BUILD_CACHE_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_BUILD_CACHE_REASON_VALUES!r}")
