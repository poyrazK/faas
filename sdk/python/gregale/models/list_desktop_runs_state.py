from typing import Literal

ListDesktopRunsState = Literal["acting", "cancelled", "failed", "queued", "succeeded", "thinking", "waiting_for_person"]

LIST_DESKTOP_RUNS_STATE_VALUES: set[ListDesktopRunsState] = {
    "acting",
    "cancelled",
    "failed",
    "queued",
    "succeeded",
    "thinking",
    "waiting_for_person",
}


def check_list_desktop_runs_state(value: str) -> ListDesktopRunsState:
    if value in LIST_DESKTOP_RUNS_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_DESKTOP_RUNS_STATE_VALUES!r}")
