from typing import Literal

ReleasePerformanceCaptureStatusStatus = Literal[
    "captured", "pending_capture", "telemetry_expired", "unavailable", "waiting_for_telemetry"
]

RELEASE_PERFORMANCE_CAPTURE_STATUS_STATUS_VALUES: set[ReleasePerformanceCaptureStatusStatus] = {
    "captured",
    "pending_capture",
    "telemetry_expired",
    "unavailable",
    "waiting_for_telemetry",
}


def check_release_performance_capture_status_status(value: str) -> ReleasePerformanceCaptureStatusStatus:
    if value in RELEASE_PERFORMANCE_CAPTURE_STATUS_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_PERFORMANCE_CAPTURE_STATUS_STATUS_VALUES!r}")
