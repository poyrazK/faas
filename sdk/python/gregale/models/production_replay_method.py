from typing import Literal

ProductionReplayMethod = Literal["GET"]

PRODUCTION_REPLAY_METHOD_VALUES: set[ProductionReplayMethod] = {
    "GET",
}


def check_production_replay_method(value: str) -> ProductionReplayMethod:
    if value in PRODUCTION_REPLAY_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PRODUCTION_REPLAY_METHOD_VALUES!r}")
