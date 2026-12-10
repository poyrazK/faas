from typing import Literal

ProjectBackupScheduleImpactEnvironmentBackupStatus = Literal[
    "cleanup_pending", "failed", "missing", "passed", "pending", "stale", "unavailable", "unmonitored", "unverified"
]

PROJECT_BACKUP_SCHEDULE_IMPACT_ENVIRONMENT_BACKUP_STATUS_VALUES: set[
    ProjectBackupScheduleImpactEnvironmentBackupStatus
] = {
    "cleanup_pending",
    "failed",
    "missing",
    "passed",
    "pending",
    "stale",
    "unavailable",
    "unmonitored",
    "unverified",
}


def check_project_backup_schedule_impact_environment_backup_status(
    value: str,
) -> ProjectBackupScheduleImpactEnvironmentBackupStatus:
    if value in PROJECT_BACKUP_SCHEDULE_IMPACT_ENVIRONMENT_BACKUP_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_IMPACT_ENVIRONMENT_BACKUP_STATUS_VALUES!r}"
    )
