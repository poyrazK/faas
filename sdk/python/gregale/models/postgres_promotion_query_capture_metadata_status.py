from typing import Literal

PostgresPromotionQueryCaptureMetadataStatus = Literal["captured", "insufficient_evidence", "pending"]

POSTGRES_PROMOTION_QUERY_CAPTURE_METADATA_STATUS_VALUES: set[PostgresPromotionQueryCaptureMetadataStatus] = {
    "captured",
    "insufficient_evidence",
    "pending",
}


def check_postgres_promotion_query_capture_metadata_status(value: str) -> PostgresPromotionQueryCaptureMetadataStatus:
    if value in POSTGRES_PROMOTION_QUERY_CAPTURE_METADATA_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_QUERY_CAPTURE_METADATA_STATUS_VALUES!r}"
    )
