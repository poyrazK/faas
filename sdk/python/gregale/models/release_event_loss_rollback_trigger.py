from typing import Literal

ReleaseEventLossRollbackTrigger = Literal["event_execution_watch", "event_loss_watch"]

RELEASE_EVENT_LOSS_ROLLBACK_TRIGGER_VALUES: set[ReleaseEventLossRollbackTrigger] = {
    "event_execution_watch",
    "event_loss_watch",
}


def check_release_event_loss_rollback_trigger(value: str) -> ReleaseEventLossRollbackTrigger:
    if value in RELEASE_EVENT_LOSS_ROLLBACK_TRIGGER_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_LOSS_ROLLBACK_TRIGGER_VALUES!r}")
