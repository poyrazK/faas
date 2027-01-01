from typing import Literal

VisualCheckPageState = Literal["changed", "failed", "first", "unchanged"]

VISUAL_CHECK_PAGE_STATE_VALUES: set[VisualCheckPageState] = {
    "changed",
    "failed",
    "first",
    "unchanged",
}


def check_visual_check_page_state(value: str) -> VisualCheckPageState:
    if value in VISUAL_CHECK_PAGE_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {VISUAL_CHECK_PAGE_STATE_VALUES!r}")
