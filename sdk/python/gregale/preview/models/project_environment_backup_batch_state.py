from typing import Literal

ProjectEnvironmentBackupBatchState = Literal["awaiting_resume", "blocked", "finished", "running", "waiting"]

PROJECT_ENVIRONMENT_BACKUP_BATCH_STATE_VALUES: set[ProjectEnvironmentBackupBatchState] = {
    "awaiting_resume",
    "blocked",
    "finished",
    "running",
    "waiting",
}


def check_project_environment_backup_batch_state(value: str) -> ProjectEnvironmentBackupBatchState:
    if value in PROJECT_ENVIRONMENT_BACKUP_BATCH_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_BATCH_STATE_VALUES!r}")
