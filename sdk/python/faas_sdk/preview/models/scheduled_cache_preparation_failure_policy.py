from typing import Literal

ScheduledCachePreparationFailurePolicy = Literal["hold", "off", "regular_refresh"]

SCHEDULED_CACHE_PREPARATION_FAILURE_POLICY_VALUES: set[ScheduledCachePreparationFailurePolicy] = {
    "hold",
    "off",
    "regular_refresh",
}


def check_scheduled_cache_preparation_failure_policy(value: str) -> ScheduledCachePreparationFailurePolicy:
    if value in SCHEDULED_CACHE_PREPARATION_FAILURE_POLICY_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {SCHEDULED_CACHE_PREPARATION_FAILURE_POLICY_VALUES!r}"
    )
