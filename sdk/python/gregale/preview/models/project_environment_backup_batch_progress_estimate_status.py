from typing import Literal

ProjectEnvironmentBackupBatchProgressEstimateStatus = Literal["complete", "estimated", "unknown"]

PROJECT_ENVIRONMENT_BACKUP_BATCH_PROGRESS_ESTIMATE_STATUS_VALUES: set[
    ProjectEnvironmentBackupBatchProgressEstimateStatus
] = {
    "complete",
    "estimated",
    "unknown",
}


def check_project_environment_backup_batch_progress_estimate_status(
    value: str,
) -> ProjectEnvironmentBackupBatchProgressEstimateStatus:
    if value in PROJECT_ENVIRONMENT_BACKUP_BATCH_PROGRESS_ESTIMATE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_BATCH_PROGRESS_ESTIMATE_STATUS_VALUES!r}"
    )
