from typing import Literal

BackupSchedulePendingFollowUpCode = Literal[
    "inspect_backup_schedule", "inspect_backup_verification", "recheck_first_run"
]

BACKUP_SCHEDULE_PENDING_FOLLOW_UP_CODE_VALUES: set[BackupSchedulePendingFollowUpCode] = {
    "inspect_backup_schedule",
    "inspect_backup_verification",
    "recheck_first_run",
}


def check_backup_schedule_pending_follow_up_code(value: str) -> BackupSchedulePendingFollowUpCode:
    if value in BACKUP_SCHEDULE_PENDING_FOLLOW_UP_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {BACKUP_SCHEDULE_PENDING_FOLLOW_UP_CODE_VALUES!r}")
