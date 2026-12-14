from typing import Literal

PostgresPromotionTimelineScope = Literal["database_wide"]

POSTGRES_PROMOTION_TIMELINE_SCOPE_VALUES: set[PostgresPromotionTimelineScope] = {
    "database_wide",
}


def check_postgres_promotion_timeline_scope(value: str) -> PostgresPromotionTimelineScope:
    if value in POSTGRES_PROMOTION_TIMELINE_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_TIMELINE_SCOPE_VALUES!r}")
