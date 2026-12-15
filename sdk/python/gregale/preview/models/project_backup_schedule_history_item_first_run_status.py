from typing import Literal

ProjectBackupScheduleHistoryItemFirstRunStatus = Literal[
    "awaiting_verification",
    "delivering",
    "delivery_failed",
    "met_headroom",
    "missed_headroom",
    "scheduled",
    "superseded",
    "tracking_unavailable",
    "verification_failed",
    "verification_unavailable",
    "verifying",
]

PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_FIRST_RUN_STATUS_VALUES: set[ProjectBackupScheduleHistoryItemFirstRunStatus] = {
    "awaiting_verification",
    "delivering",
    "delivery_failed",
    "met_headroom",
    "missed_headroom",
    "scheduled",
    "superseded",
    "tracking_unavailable",
    "verification_failed",
    "verification_unavailable",
    "verifying",
}


def check_project_backup_schedule_history_item_first_run_status(
    value: str,
) -> ProjectBackupScheduleHistoryItemFirstRunStatus:
    if value in PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_FIRST_RUN_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_FIRST_RUN_STATUS_VALUES!r}"
    )
