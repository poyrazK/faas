from typing import Literal

ReleaseEventHandlerCheckStatus = Literal["failed", "passed", "pending", "running", "timed_out"]

RELEASE_EVENT_HANDLER_CHECK_STATUS_VALUES: set[ReleaseEventHandlerCheckStatus] = {
    "failed",
    "passed",
    "pending",
    "running",
    "timed_out",
}


def check_release_event_handler_check_status(value: str) -> ReleaseEventHandlerCheckStatus:
    if value in RELEASE_EVENT_HANDLER_CHECK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_HANDLER_CHECK_STATUS_VALUES!r}")
