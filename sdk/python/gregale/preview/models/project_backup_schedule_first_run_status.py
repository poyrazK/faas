from typing import Literal

ProjectBackupScheduleFirstRunStatus = Literal[
    "awaiting_verification",
    "delivering",
    "delivery_failed",
    "met_headroom",
    "missed_headroom",
    "not_applied",
    "scheduled",
    "superseded",
    "tracking_unavailable",
    "verification_failed",
    "verification_unavailable",
    "verifying",
]

PROJECT_BACKUP_SCHEDULE_FIRST_RUN_STATUS_VALUES: set[ProjectBackupScheduleFirstRunStatus] = {
    "awaiting_verification",
    "delivering",
    "delivery_failed",
    "met_headroom",
    "missed_headroom",
    "not_applied",
    "scheduled",
    "superseded",
    "tracking_unavailable",
    "verification_failed",
    "verification_unavailable",
    "verifying",
}


def check_project_backup_schedule_first_run_status(value: str) -> ProjectBackupScheduleFirstRunStatus:
    if value in PROJECT_BACKUP_SCHEDULE_FIRST_RUN_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_FIRST_RUN_STATUS_VALUES!r}")
