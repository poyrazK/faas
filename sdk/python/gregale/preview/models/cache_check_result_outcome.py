from typing import Literal

CacheCheckResultOutcome = Literal["bypassed", "hit", "miss", "stale", "unconfirmed"]

CACHE_CHECK_RESULT_OUTCOME_VALUES: set[CacheCheckResultOutcome] = {
    "bypassed",
    "hit",
    "miss",
    "stale",
    "unconfirmed",
}


def check_cache_check_result_outcome(value: str) -> CacheCheckResultOutcome:
    if value in CACHE_CHECK_RESULT_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CACHE_CHECK_RESULT_OUTCOME_VALUES!r}")
