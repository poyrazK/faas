from typing import Literal

PostgresPromotionQueryCaptureStatus = Literal["captured", "insufficient_evidence", "pending"]

POSTGRES_PROMOTION_QUERY_CAPTURE_STATUS_VALUES: set[PostgresPromotionQueryCaptureStatus] = {
    "captured",
    "insufficient_evidence",
    "pending",
}


def check_postgres_promotion_query_capture_status(value: str) -> PostgresPromotionQueryCaptureStatus:
    if value in POSTGRES_PROMOTION_QUERY_CAPTURE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_QUERY_CAPTURE_STATUS_VALUES!r}")
