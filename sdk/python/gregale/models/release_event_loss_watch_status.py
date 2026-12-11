from typing import Literal

ReleaseEventLossWatchStatus = Literal["exceeded", "inconclusive", "observing", "passed"]

RELEASE_EVENT_LOSS_WATCH_STATUS_VALUES: set[ReleaseEventLossWatchStatus] = {
    "exceeded",
    "inconclusive",
    "observing",
    "passed",
}


def check_release_event_loss_watch_status(value: str) -> ReleaseEventLossWatchStatus:
    if value in RELEASE_EVENT_LOSS_WATCH_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_LOSS_WATCH_STATUS_VALUES!r}")
