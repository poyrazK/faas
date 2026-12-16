from typing import Literal

ReleasePerformancePromotionCaptureStatus = Literal[
    "baseline_unavailable",
    "captured",
    "pending_capture",
    "promotion_interrupted",
    "telemetry_expired",
    "unavailable",
    "waiting_for_telemetry",
]

RELEASE_PERFORMANCE_PROMOTION_CAPTURE_STATUS_VALUES: set[ReleasePerformancePromotionCaptureStatus] = {
    "baseline_unavailable",
    "captured",
    "pending_capture",
    "promotion_interrupted",
    "telemetry_expired",
    "unavailable",
    "waiting_for_telemetry",
}


def check_release_performance_promotion_capture_status(value: str) -> ReleasePerformancePromotionCaptureStatus:
    if value in RELEASE_PERFORMANCE_PROMOTION_CAPTURE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_PERFORMANCE_PROMOTION_CAPTURE_STATUS_VALUES!r}"
    )
