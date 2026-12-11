from typing import Literal

ProjectEnvironmentBackupNextStepRetryWhen = Literal["explicit_check_ready", "saved_policy_ready"]

PROJECT_ENVIRONMENT_BACKUP_NEXT_STEP_RETRY_WHEN_VALUES: set[ProjectEnvironmentBackupNextStepRetryWhen] = {
    "explicit_check_ready",
    "saved_policy_ready",
}


def check_project_environment_backup_next_step_retry_when(value: str) -> ProjectEnvironmentBackupNextStepRetryWhen:
    if value in PROJECT_ENVIRONMENT_BACKUP_NEXT_STEP_RETRY_WHEN_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_NEXT_STEP_RETRY_WHEN_VALUES!r}"
    )
