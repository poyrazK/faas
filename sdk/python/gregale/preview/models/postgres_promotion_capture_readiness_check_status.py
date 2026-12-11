from typing import Literal

PostgresPromotionCaptureReadinessCheckStatus = Literal["blocked", "not_configured", "ready", "waiting_for_samples"]

POSTGRES_PROMOTION_CAPTURE_READINESS_CHECK_STATUS_VALUES: set[PostgresPromotionCaptureReadinessCheckStatus] = {
    "blocked",
    "not_configured",
    "ready",
    "waiting_for_samples",
}


def check_postgres_promotion_capture_readiness_check_status(value: str) -> PostgresPromotionCaptureReadinessCheckStatus:
    if value in POSTGRES_PROMOTION_CAPTURE_READINESS_CHECK_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_CAPTURE_READINESS_CHECK_STATUS_VALUES!r}"
    )
