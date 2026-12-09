from typing import Literal

PostgresPromotionVerificationStatus = Literal["inconclusive", "passed", "pending", "regressed"]

POSTGRES_PROMOTION_VERIFICATION_STATUS_VALUES: set[PostgresPromotionVerificationStatus] = {
    "inconclusive",
    "passed",
    "pending",
    "regressed",
}


def check_postgres_promotion_verification_status(value: str) -> PostgresPromotionVerificationStatus:
    if value in POSTGRES_PROMOTION_VERIFICATION_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_VERIFICATION_STATUS_VALUES!r}")
