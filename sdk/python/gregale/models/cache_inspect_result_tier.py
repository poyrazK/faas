from typing import Literal

CacheInspectResultTier = Literal["local", "shared"]

CACHE_INSPECT_RESULT_TIER_VALUES: set[CacheInspectResultTier] = {
    "local",
    "shared",
}


def check_cache_inspect_result_tier(value: str) -> CacheInspectResultTier:
    if value in CACHE_INSPECT_RESULT_TIER_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CACHE_INSPECT_RESULT_TIER_VALUES!r}")
