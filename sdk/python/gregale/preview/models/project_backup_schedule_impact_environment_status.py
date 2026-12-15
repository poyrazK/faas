from typing import Literal

ProjectBackupScheduleImpactEnvironmentStatus = Literal["at_risk", "before_expiry", "unknown"]

PROJECT_BACKUP_SCHEDULE_IMPACT_ENVIRONMENT_STATUS_VALUES: set[ProjectBackupScheduleImpactEnvironmentStatus] = {
    "at_risk",
    "before_expiry",
    "unknown",
}


def check_project_backup_schedule_impact_environment_status(value: str) -> ProjectBackupScheduleImpactEnvironmentStatus:
    if value in PROJECT_BACKUP_SCHEDULE_IMPACT_ENVIRONMENT_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_IMPACT_ENVIRONMENT_STATUS_VALUES!r}"
    )
