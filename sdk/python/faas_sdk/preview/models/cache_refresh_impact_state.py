from typing import Literal

CacheRefreshImpactState = Literal[
    "baseline_unavailable", "collecting", "low_traffic", "ready", "traffic_changed", "unavailable"
]

CACHE_REFRESH_IMPACT_STATE_VALUES: set[CacheRefreshImpactState] = {
    "baseline_unavailable",
    "collecting",
    "low_traffic",
    "ready",
    "traffic_changed",
    "unavailable",
}


def check_cache_refresh_impact_state(value: str) -> CacheRefreshImpactState:
    if value in CACHE_REFRESH_IMPACT_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CACHE_REFRESH_IMPACT_STATE_VALUES!r}")
