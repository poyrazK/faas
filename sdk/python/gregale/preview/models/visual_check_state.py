from typing import Literal

VisualCheckState = Literal["changed", "failed", "first", "pending", "unchanged"]

VISUAL_CHECK_STATE_VALUES: set[VisualCheckState] = {
    "changed",
    "failed",
    "first",
    "pending",
    "unchanged",
}


def check_visual_check_state(value: str) -> VisualCheckState:
    if value in VISUAL_CHECK_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {VISUAL_CHECK_STATE_VALUES!r}")
