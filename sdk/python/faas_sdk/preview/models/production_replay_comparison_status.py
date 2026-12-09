from typing import Literal

ProductionReplayComparisonStatus = Literal["compared", "pending", "unavailable"]

PRODUCTION_REPLAY_COMPARISON_STATUS_VALUES: set[ProductionReplayComparisonStatus] = {
    "compared",
    "pending",
    "unavailable",
}


def check_production_replay_comparison_status(value: str) -> ProductionReplayComparisonStatus:
    if value in PRODUCTION_REPLAY_COMPARISON_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PRODUCTION_REPLAY_COMPARISON_STATUS_VALUES!r}")
