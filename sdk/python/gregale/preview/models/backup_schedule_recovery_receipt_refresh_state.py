from typing import Literal

BackupScheduleRecoveryReceiptRefreshState = Literal[
    "awaiting_verification", "delivering", "failed", "passed", "verifying"
]

BACKUP_SCHEDULE_RECOVERY_RECEIPT_REFRESH_STATE_VALUES: set[BackupScheduleRecoveryReceiptRefreshState] = {
    "awaiting_verification",
    "delivering",
    "failed",
    "passed",
    "verifying",
}


def check_backup_schedule_recovery_receipt_refresh_state(value: str) -> BackupScheduleRecoveryReceiptRefreshState:
    if value in BACKUP_SCHEDULE_RECOVERY_RECEIPT_REFRESH_STATE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {BACKUP_SCHEDULE_RECOVERY_RECEIPT_REFRESH_STATE_VALUES!r}"
    )
