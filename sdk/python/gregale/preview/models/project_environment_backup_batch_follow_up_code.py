from typing import Literal

ProjectEnvironmentBackupBatchFollowUpCode = Literal["plan_at_risk_backup_refresh_batch", "plan_backup_refresh_batch"]

PROJECT_ENVIRONMENT_BACKUP_BATCH_FOLLOW_UP_CODE_VALUES: set[ProjectEnvironmentBackupBatchFollowUpCode] = {
    "plan_at_risk_backup_refresh_batch",
    "plan_backup_refresh_batch",
}


def check_project_environment_backup_batch_follow_up_code(value: str) -> ProjectEnvironmentBackupBatchFollowUpCode:
    if value in PROJECT_ENVIRONMENT_BACKUP_BATCH_FOLLOW_UP_CODE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_BATCH_FOLLOW_UP_CODE_VALUES!r}"
    )
