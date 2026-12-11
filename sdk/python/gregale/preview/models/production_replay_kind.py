from typing import Literal

ProductionReplayKind = Literal["replay"]

PRODUCTION_REPLAY_KIND_VALUES: set[ProductionReplayKind] = {
    "replay",
}


def check_production_replay_kind(value: str) -> ProductionReplayKind:
    if value in PRODUCTION_REPLAY_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PRODUCTION_REPLAY_KIND_VALUES!r}")
