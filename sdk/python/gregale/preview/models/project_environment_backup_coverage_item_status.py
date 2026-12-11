from typing import Literal

ProjectEnvironmentBackupCoverageItemStatus = Literal[
    "blocked", "expired", "healthy", "not_applicable", "overdue", "unknown", "unmonitored", "warning"
]

PROJECT_ENVIRONMENT_BACKUP_COVERAGE_ITEM_STATUS_VALUES: set[ProjectEnvironmentBackupCoverageItemStatus] = {
    "blocked",
    "expired",
    "healthy",
    "not_applicable",
    "overdue",
    "unknown",
    "unmonitored",
    "warning",
}


def check_project_environment_backup_coverage_item_status(value: str) -> ProjectEnvironmentBackupCoverageItemStatus:
    if value in PROJECT_ENVIRONMENT_BACKUP_COVERAGE_ITEM_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_COVERAGE_ITEM_STATUS_VALUES!r}"
    )
