from typing import Literal

ReleaseEventLossRollbackStatus = Literal["blocked", "failed", "pending", "requested", "verified"]

RELEASE_EVENT_LOSS_ROLLBACK_STATUS_VALUES: set[ReleaseEventLossRollbackStatus] = {
    "blocked",
    "failed",
    "pending",
    "requested",
    "verified",
}


def check_release_event_loss_rollback_status(value: str) -> ReleaseEventLossRollbackStatus:
    if value in RELEASE_EVENT_LOSS_ROLLBACK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_LOSS_ROLLBACK_STATUS_VALUES!r}")
