from typing import Literal

ProductionRolloutInvestigationStatus = Literal["complete", "partial", "pending"]

PRODUCTION_ROLLOUT_INVESTIGATION_STATUS_VALUES: set[ProductionRolloutInvestigationStatus] = {
    "complete",
    "partial",
    "pending",
}


def check_production_rollout_investigation_status(value: str) -> ProductionRolloutInvestigationStatus:
    if value in PRODUCTION_ROLLOUT_INVESTIGATION_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PRODUCTION_ROLLOUT_INVESTIGATION_STATUS_VALUES!r}")
