from typing import Literal

PostgresPromotionCaptureReadinessCheckName = Literal["binding", "capture", "query_insights", "webhook"]

POSTGRES_PROMOTION_CAPTURE_READINESS_CHECK_NAME_VALUES: set[PostgresPromotionCaptureReadinessCheckName] = {
    "binding",
    "capture",
    "query_insights",
    "webhook",
}


def check_postgres_promotion_capture_readiness_check_name(value: str) -> PostgresPromotionCaptureReadinessCheckName:
    if value in POSTGRES_PROMOTION_CAPTURE_READINESS_CHECK_NAME_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_CAPTURE_READINESS_CHECK_NAME_VALUES!r}"
    )
