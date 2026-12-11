from typing import Literal

ProjectEnvironmentBackupAlertActionCode = Literal["check_environment_backups", "plan_at_risk_backup_refresh_batch"]

PROJECT_ENVIRONMENT_BACKUP_ALERT_ACTION_CODE_VALUES: set[ProjectEnvironmentBackupAlertActionCode] = {
    "check_environment_backups",
    "plan_at_risk_backup_refresh_batch",
}


def check_project_environment_backup_alert_action_code(value: str) -> ProjectEnvironmentBackupAlertActionCode:
    if value in PROJECT_ENVIRONMENT_BACKUP_ALERT_ACTION_CODE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_ALERT_ACTION_CODE_VALUES!r}"
    )
