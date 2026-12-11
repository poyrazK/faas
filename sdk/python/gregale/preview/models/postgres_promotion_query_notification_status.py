from typing import Literal

PostgresPromotionQueryNotificationStatus = Literal[
    "delivered", "delivery_unavailable", "failed", "not_triggered", "pending", "queued", "retrying", "skipped"
]

POSTGRES_PROMOTION_QUERY_NOTIFICATION_STATUS_VALUES: set[PostgresPromotionQueryNotificationStatus] = {
    "delivered",
    "delivery_unavailable",
    "failed",
    "not_triggered",
    "pending",
    "queued",
    "retrying",
    "skipped",
}


def check_postgres_promotion_query_notification_status(value: str) -> PostgresPromotionQueryNotificationStatus:
    if value in POSTGRES_PROMOTION_QUERY_NOTIFICATION_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_QUERY_NOTIFICATION_STATUS_VALUES!r}"
    )
