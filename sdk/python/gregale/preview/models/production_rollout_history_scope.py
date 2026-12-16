from typing import Literal

ProductionRolloutHistoryScope = Literal["default"]

PRODUCTION_ROLLOUT_HISTORY_SCOPE_VALUES: set[ProductionRolloutHistoryScope] = {
    "default",
}


def check_production_rollout_history_scope(value: str) -> ProductionRolloutHistoryScope:
    if value in PRODUCTION_ROLLOUT_HISTORY_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PRODUCTION_ROLLOUT_HISTORY_SCOPE_VALUES!r}")
