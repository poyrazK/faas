from typing import Literal

BackupScheduleFirstRunFollowUpCode = Literal[
    "inspect_backup_destination",
    "inspect_backup_schedule",
    "inspect_backup_verification",
    "plan_backup_refresh",
    "preview_earlier_backup_schedule",
]

BACKUP_SCHEDULE_FIRST_RUN_FOLLOW_UP_CODE_VALUES: set[BackupScheduleFirstRunFollowUpCode] = {
    "inspect_backup_destination",
    "inspect_backup_schedule",
    "inspect_backup_verification",
    "plan_backup_refresh",
    "preview_earlier_backup_schedule",
}


def check_backup_schedule_first_run_follow_up_code(value: str) -> BackupScheduleFirstRunFollowUpCode:
    if value in BACKUP_SCHEDULE_FIRST_RUN_FOLLOW_UP_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {BACKUP_SCHEDULE_FIRST_RUN_FOLLOW_UP_CODE_VALUES!r}")
