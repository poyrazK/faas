from typing import Literal

RollbackCacheStatusFirstHitState = Literal["collecting", "observed", "unavailable"]

ROLLBACK_CACHE_STATUS_FIRST_HIT_STATE_VALUES: set[RollbackCacheStatusFirstHitState] = {
    "collecting",
    "observed",
    "unavailable",
}


def check_rollback_cache_status_first_hit_state(value: str) -> RollbackCacheStatusFirstHitState:
    if value in ROLLBACK_CACHE_STATUS_FIRST_HIT_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROLLBACK_CACHE_STATUS_FIRST_HIT_STATE_VALUES!r}")
