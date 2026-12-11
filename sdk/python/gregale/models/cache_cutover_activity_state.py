from typing import Literal

CacheCutoverActivityState = Literal["collecting", "estimated", "unavailable"]

CACHE_CUTOVER_ACTIVITY_STATE_VALUES: set[CacheCutoverActivityState] = {
    "collecting",
    "estimated",
    "unavailable",
}


def check_cache_cutover_activity_state(value: str) -> CacheCutoverActivityState:
    if value in CACHE_CUTOVER_ACTIVITY_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CACHE_CUTOVER_ACTIVITY_STATE_VALUES!r}")
