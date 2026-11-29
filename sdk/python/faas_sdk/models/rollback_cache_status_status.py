from typing import Literal

RollbackCacheStatusStatus = Literal["failed", "refreshed", "refreshing", "restored", "restoring"]

ROLLBACK_CACHE_STATUS_STATUS_VALUES: set[RollbackCacheStatusStatus] = {
    "failed",
    "refreshed",
    "refreshing",
    "restored",
    "restoring",
}


def check_rollback_cache_status_status(value: str) -> RollbackCacheStatusStatus:
    if value in ROLLBACK_CACHE_STATUS_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROLLBACK_CACHE_STATUS_STATUS_VALUES!r}")
