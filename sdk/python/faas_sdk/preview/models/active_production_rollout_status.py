from typing import Literal

ActiveProductionRolloutStatus = Literal["idle", "rolling_out", "verifying"]

ACTIVE_PRODUCTION_ROLLOUT_STATUS_VALUES: set[ActiveProductionRolloutStatus] = {
    "idle",
    "rolling_out",
    "verifying",
}


def check_active_production_rollout_status(value: str) -> ActiveProductionRolloutStatus:
    if value in ACTIVE_PRODUCTION_ROLLOUT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ACTIVE_PRODUCTION_ROLLOUT_STATUS_VALUES!r}")
