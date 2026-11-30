from typing import Literal

CacheWakeRefillImpactState = Literal["baseline_unavailable", "collecting", "low_traffic", "ready", "unavailable"]

CACHE_WAKE_REFILL_IMPACT_STATE_VALUES: set[CacheWakeRefillImpactState] = {
    "baseline_unavailable",
    "collecting",
    "low_traffic",
    "ready",
    "unavailable",
}


def check_cache_wake_refill_impact_state(value: str) -> CacheWakeRefillImpactState:
    if value in CACHE_WAKE_REFILL_IMPACT_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CACHE_WAKE_REFILL_IMPACT_STATE_VALUES!r}")
