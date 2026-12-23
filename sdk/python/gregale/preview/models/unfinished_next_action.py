from typing import Literal

UnfinishedNextAction = Literal[
    "activate_production", "apply", "approve", "inspect", "promote", "review", "stage_production", "verify", "wait"
]

UNFINISHED_NEXT_ACTION_VALUES: set[UnfinishedNextAction] = {
    "activate_production",
    "apply",
    "approve",
    "inspect",
    "promote",
    "review",
    "stage_production",
    "verify",
    "wait",
}


def check_unfinished_next_action(value: str) -> UnfinishedNextAction:
    if value in UNFINISHED_NEXT_ACTION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {UNFINISHED_NEXT_ACTION_VALUES!r}")
