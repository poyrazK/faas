from typing import Literal

PostgresPromotionQueryImpactScope = Literal["database_wide"]

POSTGRES_PROMOTION_QUERY_IMPACT_SCOPE_VALUES: set[PostgresPromotionQueryImpactScope] = {
    "database_wide",
}


def check_postgres_promotion_query_impact_scope(value: str) -> PostgresPromotionQueryImpactScope:
    if value in POSTGRES_PROMOTION_QUERY_IMPACT_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_QUERY_IMPACT_SCOPE_VALUES!r}")
