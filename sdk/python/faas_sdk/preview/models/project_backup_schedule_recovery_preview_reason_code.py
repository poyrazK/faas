from typing import Literal

ProjectBackupScheduleRecoveryPreviewReasonCode = Literal[
    "destination_unavailable",
    "first_run_not_retryable",
    "recovery_already_started",
    "refresh_ready",
    "schedule_busy",
    "schedule_revision_changed",
    "schedule_unavailable",
    "source_unavailable",
]

PROJECT_BACKUP_SCHEDULE_RECOVERY_PREVIEW_REASON_CODE_VALUES: set[ProjectBackupScheduleRecoveryPreviewReasonCode] = {
    "destination_unavailable",
    "first_run_not_retryable",
    "recovery_already_started",
    "refresh_ready",
    "schedule_busy",
    "schedule_revision_changed",
    "schedule_unavailable",
    "source_unavailable",
}


def check_project_backup_schedule_recovery_preview_reason_code(
    value: str,
) -> ProjectBackupScheduleRecoveryPreviewReasonCode:
    if value in PROJECT_BACKUP_SCHEDULE_RECOVERY_PREVIEW_REASON_CODE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_RECOVERY_PREVIEW_REASON_CODE_VALUES!r}"
    )
