from typing import Literal

ReleaseRetentionCaptureStatus = Literal["ready", "scheduled", "unavailable"]

RELEASE_RETENTION_CAPTURE_STATUS_VALUES: set[ReleaseRetentionCaptureStatus] = {
    "ready",
    "scheduled",
    "unavailable",
}


def check_release_retention_capture_status(value: str) -> ReleaseRetentionCaptureStatus:
    if value in RELEASE_RETENTION_CAPTURE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_RETENTION_CAPTURE_STATUS_VALUES!r}")
