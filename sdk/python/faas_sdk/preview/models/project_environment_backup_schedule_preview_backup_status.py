from typing import Literal

ProjectEnvironmentBackupSchedulePreviewBackupStatus = Literal[
    "cleanup_pending", "failed", "missing", "passed", "pending", "stale", "unavailable", "unverified"
]

PROJECT_ENVIRONMENT_BACKUP_SCHEDULE_PREVIEW_BACKUP_STATUS_VALUES: set[
    ProjectEnvironmentBackupSchedulePreviewBackupStatus
] = {
    "cleanup_pending",
    "failed",
    "missing",
    "passed",
    "pending",
    "stale",
    "unavailable",
    "unverified",
}


def check_project_environment_backup_schedule_preview_backup_status(
    value: str,
) -> ProjectEnvironmentBackupSchedulePreviewBackupStatus:
    if value in PROJECT_ENVIRONMENT_BACKUP_SCHEDULE_PREVIEW_BACKUP_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_SCHEDULE_PREVIEW_BACKUP_STATUS_VALUES!r}"
    )
