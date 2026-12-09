from typing import Literal

ProjectBackupScheduleImpactForecastBasis = Literal["current_schedule_history"]

PROJECT_BACKUP_SCHEDULE_IMPACT_FORECAST_BASIS_VALUES: set[ProjectBackupScheduleImpactForecastBasis] = {
    "current_schedule_history",
}


def check_project_backup_schedule_impact_forecast_basis(value: str) -> ProjectBackupScheduleImpactForecastBasis:
    if value in PROJECT_BACKUP_SCHEDULE_IMPACT_FORECAST_BASIS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_IMPACT_FORECAST_BASIS_VALUES!r}"
    )
