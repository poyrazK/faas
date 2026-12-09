from typing import Literal

BackupSchedulePendingDiagnosticsLastProgressCode = Literal[
    "archive_delivered",
    "cleanup_started",
    "delivery_started",
    "export_created",
    "plan_applied",
    "sql_checked",
    "verification_admitted",
]

BACKUP_SCHEDULE_PENDING_DIAGNOSTICS_LAST_PROGRESS_CODE_VALUES: set[BackupSchedulePendingDiagnosticsLastProgressCode] = {
    "archive_delivered",
    "cleanup_started",
    "delivery_started",
    "export_created",
    "plan_applied",
    "sql_checked",
    "verification_admitted",
}


def check_backup_schedule_pending_diagnostics_last_progress_code(
    value: str,
) -> BackupSchedulePendingDiagnosticsLastProgressCode:
    if value in BACKUP_SCHEDULE_PENDING_DIAGNOSTICS_LAST_PROGRESS_CODE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {BACKUP_SCHEDULE_PENDING_DIAGNOSTICS_LAST_PROGRESS_CODE_VALUES!r}"
    )
