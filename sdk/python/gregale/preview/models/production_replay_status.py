from typing import Literal

ProductionReplayStatus = Literal["pending", "replayed", "unavailable"]

PRODUCTION_REPLAY_STATUS_VALUES: set[ProductionReplayStatus] = {
    "pending",
    "replayed",
    "unavailable",
}


def check_production_replay_status(value: str) -> ProductionReplayStatus:
    if value in PRODUCTION_REPLAY_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PRODUCTION_REPLAY_STATUS_VALUES!r}")
