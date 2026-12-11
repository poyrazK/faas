from typing import Literal

ReleaseEventExecutionWatchOnBreach = Literal["alert", "rollback"]

RELEASE_EVENT_EXECUTION_WATCH_ON_BREACH_VALUES: set[ReleaseEventExecutionWatchOnBreach] = {
    "alert",
    "rollback",
}


def check_release_event_execution_watch_on_breach(value: str) -> ReleaseEventExecutionWatchOnBreach:
    if value in RELEASE_EVENT_EXECUTION_WATCH_ON_BREACH_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_EXECUTION_WATCH_ON_BREACH_VALUES!r}")
