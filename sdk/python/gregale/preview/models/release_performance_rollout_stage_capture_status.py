from typing import Literal

ReleasePerformanceRolloutStageCaptureStatus = Literal[
    "captured", "in_progress", "pending_capture", "telemetry_expired", "unavailable", "waiting_for_telemetry"
]

RELEASE_PERFORMANCE_ROLLOUT_STAGE_CAPTURE_STATUS_VALUES: set[ReleasePerformanceRolloutStageCaptureStatus] = {
    "captured",
    "in_progress",
    "pending_capture",
    "telemetry_expired",
    "unavailable",
    "waiting_for_telemetry",
}


def check_release_performance_rollout_stage_capture_status(value: str) -> ReleasePerformanceRolloutStageCaptureStatus:
    if value in RELEASE_PERFORMANCE_ROLLOUT_STAGE_CAPTURE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_PERFORMANCE_ROLLOUT_STAGE_CAPTURE_STATUS_VALUES!r}"
    )
