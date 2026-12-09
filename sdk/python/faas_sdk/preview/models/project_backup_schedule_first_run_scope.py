from typing import Literal

ProjectBackupScheduleFirstRunScope = Literal["project_protected_environments", "selected_protected_environments"]

PROJECT_BACKUP_SCHEDULE_FIRST_RUN_SCOPE_VALUES: set[ProjectBackupScheduleFirstRunScope] = {
    "project_protected_environments",
    "selected_protected_environments",
}


def check_project_backup_schedule_first_run_scope(value: str) -> ProjectBackupScheduleFirstRunScope:
    if value in PROJECT_BACKUP_SCHEDULE_FIRST_RUN_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_FIRST_RUN_SCOPE_VALUES!r}")
