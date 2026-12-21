from typing import Literal

ProjectEnvironmentBackupCheckResponseStatus = Literal["blocked", "incomplete", "not_applicable", "ready"]

PROJECT_ENVIRONMENT_BACKUP_CHECK_RESPONSE_STATUS_VALUES: set[ProjectEnvironmentBackupCheckResponseStatus] = {
    "blocked",
    "incomplete",
    "not_applicable",
    "ready",
}


def check_project_environment_backup_check_response_status(value: str) -> ProjectEnvironmentBackupCheckResponseStatus:
    if value in PROJECT_ENVIRONMENT_BACKUP_CHECK_RESPONSE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_CHECK_RESPONSE_STATUS_VALUES!r}"
    )
