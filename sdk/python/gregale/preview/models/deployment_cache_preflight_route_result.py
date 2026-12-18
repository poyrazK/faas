from typing import Literal

DeploymentCachePreflightRouteResult = Literal["eligible", "needs_attention", "waiting"]

DEPLOYMENT_CACHE_PREFLIGHT_ROUTE_RESULT_VALUES: set[DeploymentCachePreflightRouteResult] = {
    "eligible",
    "needs_attention",
    "waiting",
}


def check_deployment_cache_preflight_route_result(value: str) -> DeploymentCachePreflightRouteResult:
    if value in DEPLOYMENT_CACHE_PREFLIGHT_ROUTE_RESULT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_CACHE_PREFLIGHT_ROUTE_RESULT_VALUES!r}")
