from typing import Literal

PostgresPromotionQueryImpactStatus = Literal["compared", "insufficient_evidence"]

POSTGRES_PROMOTION_QUERY_IMPACT_STATUS_VALUES: set[PostgresPromotionQueryImpactStatus] = {
    "compared",
    "insufficient_evidence",
}


def check_postgres_promotion_query_impact_status(value: str) -> PostgresPromotionQueryImpactStatus:
    if value in POSTGRES_PROMOTION_QUERY_IMPACT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_QUERY_IMPACT_STATUS_VALUES!r}")
