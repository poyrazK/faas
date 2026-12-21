from typing import Literal

ScheduledReleaseCacheOutcome = Literal["hold", "prepared", "regular_refresh"]

SCHEDULED_RELEASE_CACHE_OUTCOME_VALUES: set[ScheduledReleaseCacheOutcome] = {
    "hold",
    "prepared",
    "regular_refresh",
}


def check_scheduled_release_cache_outcome(value: str) -> ScheduledReleaseCacheOutcome:
    if value in SCHEDULED_RELEASE_CACHE_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SCHEDULED_RELEASE_CACHE_OUTCOME_VALUES!r}")
