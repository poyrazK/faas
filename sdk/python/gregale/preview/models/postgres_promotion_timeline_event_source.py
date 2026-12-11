from typing import Literal

PostgresPromotionTimelineEventSource = Literal["comparison", "compute_activity", "promotion"]

POSTGRES_PROMOTION_TIMELINE_EVENT_SOURCE_VALUES: set[PostgresPromotionTimelineEventSource] = {
    "comparison",
    "compute_activity",
    "promotion",
}


def check_postgres_promotion_timeline_event_source(value: str) -> PostgresPromotionTimelineEventSource:
    if value in POSTGRES_PROMOTION_TIMELINE_EVENT_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_TIMELINE_EVENT_SOURCE_VALUES!r}")
