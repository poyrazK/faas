from typing import Literal

ActiveProductionRolloutScope = Literal["default"]

ACTIVE_PRODUCTION_ROLLOUT_SCOPE_VALUES: set[ActiveProductionRolloutScope] = {
    "default",
}


def check_active_production_rollout_scope(value: str) -> ActiveProductionRolloutScope:
    if value in ACTIVE_PRODUCTION_ROLLOUT_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ACTIVE_PRODUCTION_ROLLOUT_SCOPE_VALUES!r}")
