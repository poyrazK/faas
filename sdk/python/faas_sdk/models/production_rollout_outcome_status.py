from typing import Literal

ProductionRolloutOutcomeStatus = Literal["aborted", "failed", "verified"]

PRODUCTION_ROLLOUT_OUTCOME_STATUS_VALUES: set[ProductionRolloutOutcomeStatus] = {
    "aborted",
    "failed",
    "verified",
}


def check_production_rollout_outcome_status(value: str) -> ProductionRolloutOutcomeStatus:
    if value in PRODUCTION_ROLLOUT_OUTCOME_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PRODUCTION_ROLLOUT_OUTCOME_STATUS_VALUES!r}")
