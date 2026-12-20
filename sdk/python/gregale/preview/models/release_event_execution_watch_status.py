from typing import Literal

ReleaseEventExecutionWatchStatus = Literal["exceeded", "inconclusive", "observing", "passed"]

RELEASE_EVENT_EXECUTION_WATCH_STATUS_VALUES: set[ReleaseEventExecutionWatchStatus] = {
    "exceeded",
    "inconclusive",
    "observing",
    "passed",
}


def check_release_event_execution_watch_status(value: str) -> ReleaseEventExecutionWatchStatus:
    if value in RELEASE_EVENT_EXECUTION_WATCH_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_EXECUTION_WATCH_STATUS_VALUES!r}")
