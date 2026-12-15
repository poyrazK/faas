from typing import Literal

PostgresPromotionTimelineEventPhase = Literal["after", "before", "outside", "rollout"]

POSTGRES_PROMOTION_TIMELINE_EVENT_PHASE_VALUES: set[PostgresPromotionTimelineEventPhase] = {
    "after",
    "before",
    "outside",
    "rollout",
}


def check_postgres_promotion_timeline_event_phase(value: str) -> PostgresPromotionTimelineEventPhase:
    if value in POSTGRES_PROMOTION_TIMELINE_EVENT_PHASE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_TIMELINE_EVENT_PHASE_VALUES!r}")
