from typing import Literal

CanaryCachePreparationRecoveryAction = Literal["regular_refresh", "retry"]

CANARY_CACHE_PREPARATION_RECOVERY_ACTION_VALUES: set[CanaryCachePreparationRecoveryAction] = {
    "regular_refresh",
    "retry",
}


def check_canary_cache_preparation_recovery_action(value: str) -> CanaryCachePreparationRecoveryAction:
    if value in CANARY_CACHE_PREPARATION_RECOVERY_ACTION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CANARY_CACHE_PREPARATION_RECOVERY_ACTION_VALUES!r}")
