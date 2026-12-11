from typing import Literal

CanaryCachePreparationState = Literal[
    "cancelled", "failed", "prepared", "preparing", "queued", "ready", "regular_refresh"
]

CANARY_CACHE_PREPARATION_STATE_VALUES: set[CanaryCachePreparationState] = {
    "cancelled",
    "failed",
    "prepared",
    "preparing",
    "queued",
    "ready",
    "regular_refresh",
}


def check_canary_cache_preparation_state(value: str) -> CanaryCachePreparationState:
    if value in CANARY_CACHE_PREPARATION_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CANARY_CACHE_PREPARATION_STATE_VALUES!r}")
