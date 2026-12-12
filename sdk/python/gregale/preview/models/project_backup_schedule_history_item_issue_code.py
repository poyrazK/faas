from typing import Literal

ProjectBackupScheduleHistoryItemIssueCode = Literal["first_run_overdue"]

PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_ISSUE_CODE_VALUES: set[ProjectBackupScheduleHistoryItemIssueCode] = {
    "first_run_overdue",
}


def check_project_backup_schedule_history_item_issue_code(value: str) -> ProjectBackupScheduleHistoryItemIssueCode:
    if value in PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_ISSUE_CODE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_ISSUE_CODE_VALUES!r}"
    )
