from typing import Literal

ProjectPromotionBackupBlockerStatus = Literal[
    "cleanup_pending", "failed", "missing", "pending", "stale", "unavailable", "unverified"
]

PROJECT_PROMOTION_BACKUP_BLOCKER_STATUS_VALUES: set[ProjectPromotionBackupBlockerStatus] = {
    "cleanup_pending",
    "failed",
    "missing",
    "pending",
    "stale",
    "unavailable",
    "unverified",
}


def check_project_promotion_backup_blocker_status(value: str) -> ProjectPromotionBackupBlockerStatus:
    if value in PROJECT_PROMOTION_BACKUP_BLOCKER_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_PROMOTION_BACKUP_BLOCKER_STATUS_VALUES!r}")
