from typing import Literal

PostgresPromotionCaptureReadinessStatus = Literal["blocked", "ready", "waiting_for_samples"]

POSTGRES_PROMOTION_CAPTURE_READINESS_STATUS_VALUES: set[PostgresPromotionCaptureReadinessStatus] = {
    "blocked",
    "ready",
    "waiting_for_samples",
}


def check_postgres_promotion_capture_readiness_status(value: str) -> PostgresPromotionCaptureReadinessStatus:
    if value in POSTGRES_PROMOTION_CAPTURE_READINESS_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_CAPTURE_READINESS_STATUS_VALUES!r}"
    )
