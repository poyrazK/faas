from typing import Literal

ProjectBackupScheduleRecoveryPreviewStatus = Literal["blocked", "ready", "superseded"]

PROJECT_BACKUP_SCHEDULE_RECOVERY_PREVIEW_STATUS_VALUES: set[ProjectBackupScheduleRecoveryPreviewStatus] = {
    "blocked",
    "ready",
    "superseded",
}


def check_project_backup_schedule_recovery_preview_status(value: str) -> ProjectBackupScheduleRecoveryPreviewStatus:
    if value in PROJECT_BACKUP_SCHEDULE_RECOVERY_PREVIEW_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_RECOVERY_PREVIEW_STATUS_VALUES!r}"
    )
