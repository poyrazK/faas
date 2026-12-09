from typing import Literal

ProjectEnvironmentBackupSchedulePreviewForecastBasis = Literal["current_schedule_history"]

PROJECT_ENVIRONMENT_BACKUP_SCHEDULE_PREVIEW_FORECAST_BASIS_VALUES: set[
    ProjectEnvironmentBackupSchedulePreviewForecastBasis
] = {
    "current_schedule_history",
}


def check_project_environment_backup_schedule_preview_forecast_basis(
    value: str,
) -> ProjectEnvironmentBackupSchedulePreviewForecastBasis:
    if value in PROJECT_ENVIRONMENT_BACKUP_SCHEDULE_PREVIEW_FORECAST_BASIS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_SCHEDULE_PREVIEW_FORECAST_BASIS_VALUES!r}"
    )
