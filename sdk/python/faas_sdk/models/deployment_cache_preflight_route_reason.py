from typing import Literal

DeploymentCachePreflightRouteReason = Literal[
    "cache_control",
    "candidate_not_running",
    "incomplete_response",
    "invalid_cache_tags",
    "response_too_large",
    "response_unavailable",
    "rule_changed",
    "sets_cookie",
    "unexpected_status",
    "unsupported_vary",
]

DEPLOYMENT_CACHE_PREFLIGHT_ROUTE_REASON_VALUES: set[DeploymentCachePreflightRouteReason] = {
    "cache_control",
    "candidate_not_running",
    "incomplete_response",
    "invalid_cache_tags",
    "response_too_large",
    "response_unavailable",
    "rule_changed",
    "sets_cookie",
    "unexpected_status",
    "unsupported_vary",
}


def check_deployment_cache_preflight_route_reason(value: str) -> DeploymentCachePreflightRouteReason:
    if value in DEPLOYMENT_CACHE_PREFLIGHT_ROUTE_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEPLOYMENT_CACHE_PREFLIGHT_ROUTE_REASON_VALUES!r}")
