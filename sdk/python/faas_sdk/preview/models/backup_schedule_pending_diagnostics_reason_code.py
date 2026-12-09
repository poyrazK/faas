from typing import Literal

BackupSchedulePendingDiagnosticsReasonCode = Literal[
    "archive_ready_for_delivery",
    "evidence_unavailable",
    "export_queued",
    "export_running",
    "schedule_retry_backoff",
    "scheduled_start_pending",
    "verification_admission_pending",
    "verification_checking",
    "verification_cleaning_up",
    "verification_queued",
    "verification_restoring",
    "verification_retry_backoff",
    "verification_slot_occupied",
]

BACKUP_SCHEDULE_PENDING_DIAGNOSTICS_REASON_CODE_VALUES: set[BackupSchedulePendingDiagnosticsReasonCode] = {
    "archive_ready_for_delivery",
    "evidence_unavailable",
    "export_queued",
    "export_running",
    "schedule_retry_backoff",
    "scheduled_start_pending",
    "verification_admission_pending",
    "verification_checking",
    "verification_cleaning_up",
    "verification_queued",
    "verification_restoring",
    "verification_retry_backoff",
    "verification_slot_occupied",
}


def check_backup_schedule_pending_diagnostics_reason_code(value: str) -> BackupSchedulePendingDiagnosticsReasonCode:
    if value in BACKUP_SCHEDULE_PENDING_DIAGNOSTICS_REASON_CODE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {BACKUP_SCHEDULE_PENDING_DIAGNOSTICS_REASON_CODE_VALUES!r}"
    )
