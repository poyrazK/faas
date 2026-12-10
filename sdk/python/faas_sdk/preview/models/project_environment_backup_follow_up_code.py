from typing import Literal

ProjectEnvironmentBackupFollowUpCode = Literal[
    "check_environment_backups", "follow_backup_refresh", "inspect_backup_destination", "plan_backup_refresh"
]

PROJECT_ENVIRONMENT_BACKUP_FOLLOW_UP_CODE_VALUES: set[ProjectEnvironmentBackupFollowUpCode] = {
    "check_environment_backups",
    "follow_backup_refresh",
    "inspect_backup_destination",
    "plan_backup_refresh",
}


def check_project_environment_backup_follow_up_code(value: str) -> ProjectEnvironmentBackupFollowUpCode:
    if value in PROJECT_ENVIRONMENT_BACKUP_FOLLOW_UP_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_FOLLOW_UP_CODE_VALUES!r}")
