from typing import Literal

ProjectBackupScheduleHistoryItemRevisionStatus = Literal["active", "disabled", "replaced", "unknown"]

PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_REVISION_STATUS_VALUES: set[ProjectBackupScheduleHistoryItemRevisionStatus] = {
    "active",
    "disabled",
    "replaced",
    "unknown",
}


def check_project_backup_schedule_history_item_revision_status(
    value: str,
) -> ProjectBackupScheduleHistoryItemRevisionStatus:
    if value in PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_REVISION_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_REVISION_STATUS_VALUES!r}"
    )
