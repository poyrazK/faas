from typing import Literal

ProjectEnvironmentBackupAlertCode = Literal["environment_backup_expired", "environment_backup_expiring"]

PROJECT_ENVIRONMENT_BACKUP_ALERT_CODE_VALUES: set[ProjectEnvironmentBackupAlertCode] = {
    "environment_backup_expired",
    "environment_backup_expiring",
}


def check_project_environment_backup_alert_code(value: str) -> ProjectEnvironmentBackupAlertCode:
    if value in PROJECT_ENVIRONMENT_BACKUP_ALERT_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_ALERT_CODE_VALUES!r}")
