from typing import Literal

ListSandboxesState = Literal[
    "closed", "expired", "failed", "frozen", "paused", "pausing", "queued", "ready", "resuming", "starting"
]

LIST_SANDBOXES_STATE_VALUES: set[ListSandboxesState] = {
    "closed",
    "expired",
    "failed",
    "frozen",
    "paused",
    "pausing",
    "queued",
    "ready",
    "resuming",
    "starting",
}


def check_list_sandboxes_state(value: str) -> ListSandboxesState:
    if value in LIST_SANDBOXES_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_SANDBOXES_STATE_VALUES!r}")
