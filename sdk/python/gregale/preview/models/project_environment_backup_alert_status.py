from typing import Literal

ProjectEnvironmentBackupAlertStatus = Literal["expired", "warning"]

PROJECT_ENVIRONMENT_BACKUP_ALERT_STATUS_VALUES: set[ProjectEnvironmentBackupAlertStatus] = {
    "expired",
    "warning",
}


def check_project_environment_backup_alert_status(value: str) -> ProjectEnvironmentBackupAlertStatus:
    if value in PROJECT_ENVIRONMENT_BACKUP_ALERT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_ALERT_STATUS_VALUES!r}")
