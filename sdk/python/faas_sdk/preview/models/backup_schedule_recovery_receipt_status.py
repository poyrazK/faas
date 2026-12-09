from typing import Literal

BackupScheduleRecoveryReceiptStatus = Literal["failed", "in_progress", "not_started", "verified"]

BACKUP_SCHEDULE_RECOVERY_RECEIPT_STATUS_VALUES: set[BackupScheduleRecoveryReceiptStatus] = {
    "failed",
    "in_progress",
    "not_started",
    "verified",
}


def check_backup_schedule_recovery_receipt_status(value: str) -> BackupScheduleRecoveryReceiptStatus:
    if value in BACKUP_SCHEDULE_RECOVERY_RECEIPT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {BACKUP_SCHEDULE_RECOVERY_RECEIPT_STATUS_VALUES!r}")
