from typing import Literal

ProjectEnvironmentBackupCompletionForecastStatus = Literal["estimated", "unknown"]

PROJECT_ENVIRONMENT_BACKUP_COMPLETION_FORECAST_STATUS_VALUES: set[ProjectEnvironmentBackupCompletionForecastStatus] = {
    "estimated",
    "unknown",
}


def check_project_environment_backup_completion_forecast_status(
    value: str,
) -> ProjectEnvironmentBackupCompletionForecastStatus:
    if value in PROJECT_ENVIRONMENT_BACKUP_COMPLETION_FORECAST_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_COMPLETION_FORECAST_STATUS_VALUES!r}"
    )
