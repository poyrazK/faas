from typing import Literal

ListProductionRolloutOutcomesStatus = Literal["aborted", "failed", "verified"]

LIST_PRODUCTION_ROLLOUT_OUTCOMES_STATUS_VALUES: set[ListProductionRolloutOutcomesStatus] = {
    "aborted",
    "failed",
    "verified",
}


def check_list_production_rollout_outcomes_status(value: str) -> ListProductionRolloutOutcomesStatus:
    if value in LIST_PRODUCTION_ROLLOUT_OUTCOMES_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_PRODUCTION_ROLLOUT_OUTCOMES_STATUS_VALUES!r}")
