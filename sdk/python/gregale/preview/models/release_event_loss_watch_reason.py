from typing import Literal

ReleaseEventLossWatchReason = Literal[
    "budget_exceeded",
    "collecting",
    "incomplete_evidence",
    "insufficient_sample",
    "no_predecessor",
    "window_ended_early",
    "within_budget",
]

RELEASE_EVENT_LOSS_WATCH_REASON_VALUES: set[ReleaseEventLossWatchReason] = {
    "budget_exceeded",
    "collecting",
    "incomplete_evidence",
    "insufficient_sample",
    "no_predecessor",
    "window_ended_early",
    "within_budget",
}


def check_release_event_loss_watch_reason(value: str) -> ReleaseEventLossWatchReason:
    if value in RELEASE_EVENT_LOSS_WATCH_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_LOSS_WATCH_REASON_VALUES!r}")
