from typing import Literal

ProjectBackupScheduleImpactScope = Literal["project_protected_environments", "selected_protected_environments"]

PROJECT_BACKUP_SCHEDULE_IMPACT_SCOPE_VALUES: set[ProjectBackupScheduleImpactScope] = {
    "project_protected_environments",
    "selected_protected_environments",
}


def check_project_backup_schedule_impact_scope(value: str) -> ProjectBackupScheduleImpactScope:
    if value in PROJECT_BACKUP_SCHEDULE_IMPACT_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_IMPACT_SCOPE_VALUES!r}")
