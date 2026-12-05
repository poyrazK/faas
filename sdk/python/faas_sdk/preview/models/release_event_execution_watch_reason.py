from typing import Literal

ReleaseEventExecutionWatchReason = Literal[
    "collecting",
    "failure_budget_exceeded",
    "incomplete_evidence",
    "insufficient_events",
    "release_replaced",
    "terminal_failure_budget_exceeded",
    "within_budget",
]

RELEASE_EVENT_EXECUTION_WATCH_REASON_VALUES: set[ReleaseEventExecutionWatchReason] = {
    "collecting",
    "failure_budget_exceeded",
    "incomplete_evidence",
    "insufficient_events",
    "release_replaced",
    "terminal_failure_budget_exceeded",
    "within_budget",
}


def check_release_event_execution_watch_reason(value: str) -> ReleaseEventExecutionWatchReason:
    if value in RELEASE_EVENT_EXECUTION_WATCH_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_EXECUTION_WATCH_REASON_VALUES!r}")
