from typing import Literal

ProjectEnvironmentBackupBatchDatabaseAction = Literal["in_progress", "needs_attention", "ready", "refresh"]

PROJECT_ENVIRONMENT_BACKUP_BATCH_DATABASE_ACTION_VALUES: set[ProjectEnvironmentBackupBatchDatabaseAction] = {
    "in_progress",
    "needs_attention",
    "ready",
    "refresh",
}


def check_project_environment_backup_batch_database_action(value: str) -> ProjectEnvironmentBackupBatchDatabaseAction:
    if value in PROJECT_ENVIRONMENT_BACKUP_BATCH_DATABASE_ACTION_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_BATCH_DATABASE_ACTION_VALUES!r}"
    )
