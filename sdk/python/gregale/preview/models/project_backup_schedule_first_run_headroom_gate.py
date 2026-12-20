from typing import Literal

ProjectBackupScheduleFirstRunHeadroomGate = Literal["failed", "passed", "pending", "unavailable"]

PROJECT_BACKUP_SCHEDULE_FIRST_RUN_HEADROOM_GATE_VALUES: set[ProjectBackupScheduleFirstRunHeadroomGate] = {
    "failed",
    "passed",
    "pending",
    "unavailable",
}


def check_project_backup_schedule_first_run_headroom_gate(value: str) -> ProjectBackupScheduleFirstRunHeadroomGate:
    if value in PROJECT_BACKUP_SCHEDULE_FIRST_RUN_HEADROOM_GATE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_FIRST_RUN_HEADROOM_GATE_VALUES!r}"
    )
