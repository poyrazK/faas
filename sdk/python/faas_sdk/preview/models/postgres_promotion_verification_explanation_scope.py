from typing import Literal

PostgresPromotionVerificationExplanationScope = Literal["database_wide"]

POSTGRES_PROMOTION_VERIFICATION_EXPLANATION_SCOPE_VALUES: set[PostgresPromotionVerificationExplanationScope] = {
    "database_wide",
}


def check_postgres_promotion_verification_explanation_scope(
    value: str,
) -> PostgresPromotionVerificationExplanationScope:
    if value in POSTGRES_PROMOTION_VERIFICATION_EXPLANATION_SCOPE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_VERIFICATION_EXPLANATION_SCOPE_VALUES!r}"
    )
