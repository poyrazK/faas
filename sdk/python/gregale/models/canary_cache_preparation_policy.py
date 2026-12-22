from typing import Literal

CanaryCachePreparationPolicy = Literal["hold", "regular_refresh"]

CANARY_CACHE_PREPARATION_POLICY_VALUES: set[CanaryCachePreparationPolicy] = {
    "hold",
    "regular_refresh",
}


def check_canary_cache_preparation_policy(value: str) -> CanaryCachePreparationPolicy:
    if value in CANARY_CACHE_PREPARATION_POLICY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CANARY_CACHE_PREPARATION_POLICY_VALUES!r}")
