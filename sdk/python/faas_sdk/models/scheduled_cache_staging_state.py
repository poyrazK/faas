from typing import Literal

ScheduledCacheStagingState = Literal["preparing", "ready", "refresh_needed", "staging", "waiting"]

SCHEDULED_CACHE_STAGING_STATE_VALUES: set[ScheduledCacheStagingState] = {
    "preparing",
    "ready",
    "refresh_needed",
    "staging",
    "waiting",
}


def check_scheduled_cache_staging_state(value: str) -> ScheduledCacheStagingState:
    if value in SCHEDULED_CACHE_STAGING_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SCHEDULED_CACHE_STAGING_STATE_VALUES!r}")
