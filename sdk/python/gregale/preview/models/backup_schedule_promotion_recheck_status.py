from typing import Literal

BackupSchedulePromotionRecheckStatus = Literal["blocked", "incomplete", "ready"]

BACKUP_SCHEDULE_PROMOTION_RECHECK_STATUS_VALUES: set[BackupSchedulePromotionRecheckStatus] = {
    "blocked",
    "incomplete",
    "ready",
}


def check_backup_schedule_promotion_recheck_status(value: str) -> BackupSchedulePromotionRecheckStatus:
    if value in BACKUP_SCHEDULE_PROMOTION_RECHECK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {BACKUP_SCHEDULE_PROMOTION_RECHECK_STATUS_VALUES!r}")
