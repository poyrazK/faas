from typing import Literal

ReleaseEventHandlerResultStatus = Literal[
    "awaiting_acknowledgment", "failed", "passed", "pending", "running", "timed_out"
]

RELEASE_EVENT_HANDLER_RESULT_STATUS_VALUES: set[ReleaseEventHandlerResultStatus] = {
    "awaiting_acknowledgment",
    "failed",
    "passed",
    "pending",
    "running",
    "timed_out",
}


def check_release_event_handler_result_status(value: str) -> ReleaseEventHandlerResultStatus:
    if value in RELEASE_EVENT_HANDLER_RESULT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_HANDLER_RESULT_STATUS_VALUES!r}")
