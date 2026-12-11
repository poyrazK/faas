from typing import Literal

PostgresPromotionCaptureHistoryItemStatus = Literal[
    "captured", "expired", "insufficient_evidence", "not_recorded", "pending", "skipped", "unavailable"
]

POSTGRES_PROMOTION_CAPTURE_HISTORY_ITEM_STATUS_VALUES: set[PostgresPromotionCaptureHistoryItemStatus] = {
    "captured",
    "expired",
    "insufficient_evidence",
    "not_recorded",
    "pending",
    "skipped",
    "unavailable",
}


def check_postgres_promotion_capture_history_item_status(value: str) -> PostgresPromotionCaptureHistoryItemStatus:
    if value in POSTGRES_PROMOTION_CAPTURE_HISTORY_ITEM_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_CAPTURE_HISTORY_ITEM_STATUS_VALUES!r}"
    )
