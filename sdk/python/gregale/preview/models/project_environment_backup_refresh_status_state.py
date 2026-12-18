from typing import Literal

ProjectEnvironmentBackupRefreshStatusState = Literal[
    "awaiting_verification", "cleaning_up", "delivering", "exporting", "failed", "passed", "verifying"
]

PROJECT_ENVIRONMENT_BACKUP_REFRESH_STATUS_STATE_VALUES: set[ProjectEnvironmentBackupRefreshStatusState] = {
    "awaiting_verification",
    "cleaning_up",
    "delivering",
    "exporting",
    "failed",
    "passed",
    "verifying",
}


def check_project_environment_backup_refresh_status_state(value: str) -> ProjectEnvironmentBackupRefreshStatusState:
    if value in PROJECT_ENVIRONMENT_BACKUP_REFRESH_STATUS_STATE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_REFRESH_STATUS_STATE_VALUES!r}"
    )
