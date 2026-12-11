from typing import Literal

ProjectEnvironmentBackupBatchProgressActivePhase = Literal[
    "awaiting_verification", "cleaning_up", "delivering", "exporting", "verifying"
]

PROJECT_ENVIRONMENT_BACKUP_BATCH_PROGRESS_ACTIVE_PHASE_VALUES: set[ProjectEnvironmentBackupBatchProgressActivePhase] = {
    "awaiting_verification",
    "cleaning_up",
    "delivering",
    "exporting",
    "verifying",
}


def check_project_environment_backup_batch_progress_active_phase(
    value: str,
) -> ProjectEnvironmentBackupBatchProgressActivePhase:
    if value in PROJECT_ENVIRONMENT_BACKUP_BATCH_PROGRESS_ACTIVE_PHASE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_BATCH_PROGRESS_ACTIVE_PHASE_VALUES!r}"
    )
