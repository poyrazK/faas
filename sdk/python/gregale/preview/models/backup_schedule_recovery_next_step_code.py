from typing import Literal

BackupScheduleRecoveryNextStepCode = Literal[
    "inspect_schedule_recovery_failure",
    "poll_schedule_recovery",
    "preview_schedule_recovery",
    "recheck_promotion_backup_gates",
]

BACKUP_SCHEDULE_RECOVERY_NEXT_STEP_CODE_VALUES: set[BackupScheduleRecoveryNextStepCode] = {
    "inspect_schedule_recovery_failure",
    "poll_schedule_recovery",
    "preview_schedule_recovery",
    "recheck_promotion_backup_gates",
}


def check_backup_schedule_recovery_next_step_code(value: str) -> BackupScheduleRecoveryNextStepCode:
    if value in BACKUP_SCHEDULE_RECOVERY_NEXT_STEP_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {BACKUP_SCHEDULE_RECOVERY_NEXT_STEP_CODE_VALUES!r}")
