from typing import Literal

ProjectBackupScheduleCandidateStatus = Literal["at_risk", "below_minimum_headroom", "fits", "unknown"]

PROJECT_BACKUP_SCHEDULE_CANDIDATE_STATUS_VALUES: set[ProjectBackupScheduleCandidateStatus] = {
    "at_risk",
    "below_minimum_headroom",
    "fits",
    "unknown",
}


def check_project_backup_schedule_candidate_status(value: str) -> ProjectBackupScheduleCandidateStatus:
    if value in PROJECT_BACKUP_SCHEDULE_CANDIDATE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_BACKUP_SCHEDULE_CANDIDATE_STATUS_VALUES!r}")
