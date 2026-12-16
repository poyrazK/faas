from typing import Literal

ProjectBackupScheduleImpactStatus = Literal["at_risk", "before_expiry", "unknown"]

PROJECT_BACKUP_SCHEDULE_IMPACT_STATUS_VALUES: set[ProjectBackupScheduleImpactStatus] = {
    "at_risk",
    "before_expiry",
    "unknown",
}


def check_project_backup_schedule_impact_status(value: str) -> ProjectBackupScheduleImpactStatus:
    if value in PROJECT_BACKUP_SCHEDULE_IMPACT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_IMPACT_STATUS_VALUES!r}")
