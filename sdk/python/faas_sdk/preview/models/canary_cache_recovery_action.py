from typing import Literal

CanaryCacheRecoveryAction = Literal["regular_refresh", "retry"]

CANARY_CACHE_RECOVERY_ACTION_VALUES: set[CanaryCacheRecoveryAction] = {
    "regular_refresh",
    "retry",
}


def check_canary_cache_recovery_action(value: str) -> CanaryCacheRecoveryAction:
    if value in CANARY_CACHE_RECOVERY_ACTION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CANARY_CACHE_RECOVERY_ACTION_VALUES!r}")
