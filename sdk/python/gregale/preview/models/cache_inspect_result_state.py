from typing import Literal

CacheInspectResultState = Literal["fresh", "missing", "stale", "unavailable"]

CACHE_INSPECT_RESULT_STATE_VALUES: set[CacheInspectResultState] = {
    "fresh",
    "missing",
    "stale",
    "unavailable",
}


def check_cache_inspect_result_state(value: str) -> CacheInspectResultState:
    if value in CACHE_INSPECT_RESULT_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CACHE_INSPECT_RESULT_STATE_VALUES!r}")
