from typing import Literal

PostgresPromotionTimelineSnapshotStatus = Literal["expired", "not_recorded", "pending", "saved", "unavailable"]

POSTGRES_PROMOTION_TIMELINE_SNAPSHOT_STATUS_VALUES: set[PostgresPromotionTimelineSnapshotStatus] = {
    "expired",
    "not_recorded",
    "pending",
    "saved",
    "unavailable",
}


def check_postgres_promotion_timeline_snapshot_status(value: str) -> PostgresPromotionTimelineSnapshotStatus:
    if value in POSTGRES_PROMOTION_TIMELINE_SNAPSHOT_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_TIMELINE_SNAPSHOT_STATUS_VALUES!r}"
    )
