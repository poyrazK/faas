from typing import Literal

EnvironmentChangeState = Literal["approved", "expired", "pending", "rejected", "superseded"]

ENVIRONMENT_CHANGE_STATE_VALUES: set[EnvironmentChangeState] = {
    "approved",
    "expired",
    "pending",
    "rejected",
    "superseded",
}


def check_environment_change_state(value: str) -> EnvironmentChangeState:
    if value in ENVIRONMENT_CHANGE_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ENVIRONMENT_CHANGE_STATE_VALUES!r}")
