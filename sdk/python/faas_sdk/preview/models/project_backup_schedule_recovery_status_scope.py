from typing import Literal

ProjectBackupScheduleRecoveryStatusScope = Literal["project_protected_environments", "selected_protected_environments"]

PROJECT_BACKUP_SCHEDULE_RECOVERY_STATUS_SCOPE_VALUES: set[ProjectBackupScheduleRecoveryStatusScope] = {
    "project_protected_environments",
    "selected_protected_environments",
}


def check_project_backup_schedule_recovery_status_scope(value: str) -> ProjectBackupScheduleRecoveryStatusScope:
    if value in PROJECT_BACKUP_SCHEDULE_RECOVERY_STATUS_SCOPE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_RECOVERY_STATUS_SCOPE_VALUES!r}"
    )
