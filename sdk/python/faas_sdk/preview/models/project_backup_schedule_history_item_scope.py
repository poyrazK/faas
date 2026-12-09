from typing import Literal

ProjectBackupScheduleHistoryItemScope = Literal["project_protected_environments", "selected_protected_environments"]

PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_SCOPE_VALUES: set[ProjectBackupScheduleHistoryItemScope] = {
    "project_protected_environments",
    "selected_protected_environments",
}


def check_project_backup_schedule_history_item_scope(value: str) -> ProjectBackupScheduleHistoryItemScope:
    if value in PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_SCOPE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_SCOPE_VALUES!r}"
    )
