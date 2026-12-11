from typing import Literal

ProjectEnvironmentBackupScheduleTimingCode = Literal[
    "manual_verification",
    "refresh_in_progress",
    "schedule_after_expiry",
    "schedule_at_expiry",
    "schedule_before_expiry",
    "schedule_missing",
]

PROJECT_ENVIRONMENT_BACKUP_SCHEDULE_TIMING_CODE_VALUES: set[ProjectEnvironmentBackupScheduleTimingCode] = {
    "manual_verification",
    "refresh_in_progress",
    "schedule_after_expiry",
    "schedule_at_expiry",
    "schedule_before_expiry",
    "schedule_missing",
}


def check_project_environment_backup_schedule_timing_code(value: str) -> ProjectEnvironmentBackupScheduleTimingCode:
    if value in PROJECT_ENVIRONMENT_BACKUP_SCHEDULE_TIMING_CODE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_SCHEDULE_TIMING_CODE_VALUES!r}"
    )
