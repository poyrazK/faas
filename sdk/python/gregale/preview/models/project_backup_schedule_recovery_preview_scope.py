from typing import Literal

ProjectBackupScheduleRecoveryPreviewScope = Literal["project_protected_environments", "selected_protected_environments"]

PROJECT_BACKUP_SCHEDULE_RECOVERY_PREVIEW_SCOPE_VALUES: set[ProjectBackupScheduleRecoveryPreviewScope] = {
    "project_protected_environments",
    "selected_protected_environments",
}


def check_project_backup_schedule_recovery_preview_scope(value: str) -> ProjectBackupScheduleRecoveryPreviewScope:
    if value in PROJECT_BACKUP_SCHEDULE_RECOVERY_PREVIEW_SCOPE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_RECOVERY_PREVIEW_SCOPE_VALUES!r}"
    )
