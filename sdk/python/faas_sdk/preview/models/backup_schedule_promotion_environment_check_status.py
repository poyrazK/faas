from typing import Literal

BackupSchedulePromotionEnvironmentCheckStatus = Literal["blocked", "incomplete", "not_applicable", "ready"]

BACKUP_SCHEDULE_PROMOTION_ENVIRONMENT_CHECK_STATUS_VALUES: set[BackupSchedulePromotionEnvironmentCheckStatus] = {
    "blocked",
    "incomplete",
    "not_applicable",
    "ready",
}


def check_backup_schedule_promotion_environment_check_status(
    value: str,
) -> BackupSchedulePromotionEnvironmentCheckStatus:
    if value in BACKUP_SCHEDULE_PROMOTION_ENVIRONMENT_CHECK_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {BACKUP_SCHEDULE_PROMOTION_ENVIRONMENT_CHECK_STATUS_VALUES!r}"
    )
