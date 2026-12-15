from typing import Literal

BackupScheduleFirstRunNotificationStatus = Literal["failed", "queued", "sent", "skipped", "waiting"]

BACKUP_SCHEDULE_FIRST_RUN_NOTIFICATION_STATUS_VALUES: set[BackupScheduleFirstRunNotificationStatus] = {
    "failed",
    "queued",
    "sent",
    "skipped",
    "waiting",
}


def check_backup_schedule_first_run_notification_status(value: str) -> BackupScheduleFirstRunNotificationStatus:
    if value in BACKUP_SCHEDULE_FIRST_RUN_NOTIFICATION_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {BACKUP_SCHEDULE_FIRST_RUN_NOTIFICATION_STATUS_VALUES!r}"
    )
