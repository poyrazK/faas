from typing import Literal

ProjectEnvironmentBackupAlertItemStatus = Literal["expired", "warning"]

PROJECT_ENVIRONMENT_BACKUP_ALERT_ITEM_STATUS_VALUES: set[ProjectEnvironmentBackupAlertItemStatus] = {
    "expired",
    "warning",
}


def check_project_environment_backup_alert_item_status(value: str) -> ProjectEnvironmentBackupAlertItemStatus:
    if value in PROJECT_ENVIRONMENT_BACKUP_ALERT_ITEM_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_ALERT_ITEM_STATUS_VALUES!r}"
    )
