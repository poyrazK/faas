from typing import Literal

ProjectBackupScheduleHistoryItemHeadroomGate = Literal["failed", "passed", "pending", "unavailable"]

PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_HEADROOM_GATE_VALUES: set[ProjectBackupScheduleHistoryItemHeadroomGate] = {
    "failed",
    "passed",
    "pending",
    "unavailable",
}


def check_project_backup_schedule_history_item_headroom_gate(
    value: str,
) -> ProjectBackupScheduleHistoryItemHeadroomGate:
    if value in PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_HEADROOM_GATE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_HISTORY_ITEM_HEADROOM_GATE_VALUES!r}"
    )
