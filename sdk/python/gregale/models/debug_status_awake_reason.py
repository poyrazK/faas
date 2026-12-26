from typing import Literal

DebugStatusAwakeReason = Literal["cpu", "net", "not_paused", "requests"]

DEBUG_STATUS_AWAKE_REASON_VALUES: set[DebugStatusAwakeReason] = {
    "cpu",
    "net",
    "not_paused",
    "requests",
}


def check_debug_status_awake_reason(value: str) -> DebugStatusAwakeReason:
    if value in DEBUG_STATUS_AWAKE_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DEBUG_STATUS_AWAKE_REASON_VALUES!r}")
