from typing import Literal

ProjectBackupScheduleRecommendationsStatus = Literal["evidence_incomplete", "no_matching_time", "recommended"]

PROJECT_BACKUP_SCHEDULE_RECOMMENDATIONS_STATUS_VALUES: set[ProjectBackupScheduleRecommendationsStatus] = {
    "evidence_incomplete",
    "no_matching_time",
    "recommended",
}


def check_project_backup_schedule_recommendations_status(value: str) -> ProjectBackupScheduleRecommendationsStatus:
    if value in PROJECT_BACKUP_SCHEDULE_RECOMMENDATIONS_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_RECOMMENDATIONS_STATUS_VALUES!r}"
    )
