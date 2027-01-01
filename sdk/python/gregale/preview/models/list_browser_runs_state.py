from typing import Literal

ListBrowserRunsState = Literal["acting", "cancelled", "failed", "queued", "succeeded", "thinking", "waiting_for_person"]

LIST_BROWSER_RUNS_STATE_VALUES: set[ListBrowserRunsState] = {
    "acting",
    "cancelled",
    "failed",
    "queued",
    "succeeded",
    "thinking",
    "waiting_for_person",
}


def check_list_browser_runs_state(value: str) -> ListBrowserRunsState:
    if value in LIST_BROWSER_RUNS_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_BROWSER_RUNS_STATE_VALUES!r}")
