from typing import Literal

ProjectPromotionPostgresRecoveryStatus = Literal["attention", "not_applicable", "ready", "unknown"]

PROJECT_PROMOTION_POSTGRES_RECOVERY_STATUS_VALUES: set[ProjectPromotionPostgresRecoveryStatus] = {
    "attention",
    "not_applicable",
    "ready",
    "unknown",
}


def check_project_promotion_postgres_recovery_status(value: str) -> ProjectPromotionPostgresRecoveryStatus:
    if value in PROJECT_PROMOTION_POSTGRES_RECOVERY_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_PROMOTION_POSTGRES_RECOVERY_STATUS_VALUES!r}"
    )
