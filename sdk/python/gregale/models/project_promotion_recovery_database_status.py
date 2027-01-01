from typing import Literal

ProjectPromotionRecoveryDatabaseStatus = Literal[
    "blocked", "failed", "missing", "not_applicable", "passed", "pending", "stale", "unavailable", "unknown"
]

PROJECT_PROMOTION_RECOVERY_DATABASE_STATUS_VALUES: set[ProjectPromotionRecoveryDatabaseStatus] = {
    "blocked",
    "failed",
    "missing",
    "not_applicable",
    "passed",
    "pending",
    "stale",
    "unavailable",
    "unknown",
}


def check_project_promotion_recovery_database_status(value: str) -> ProjectPromotionRecoveryDatabaseStatus:
    if value in PROJECT_PROMOTION_RECOVERY_DATABASE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_PROMOTION_RECOVERY_DATABASE_STATUS_VALUES!r}"
    )
