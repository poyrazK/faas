from typing import Literal

ReleaseEventLossWatchOnBreach = Literal["alert", "rollback"]

RELEASE_EVENT_LOSS_WATCH_ON_BREACH_VALUES: set[ReleaseEventLossWatchOnBreach] = {
    "alert",
    "rollback",
}


def check_release_event_loss_watch_on_breach(value: str) -> ReleaseEventLossWatchOnBreach:
    if value in RELEASE_EVENT_LOSS_WATCH_ON_BREACH_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_LOSS_WATCH_ON_BREACH_VALUES!r}")
