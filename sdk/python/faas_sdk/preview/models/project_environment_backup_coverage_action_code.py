from typing import Literal

ProjectEnvironmentBackupCoverageActionCode = Literal["check_environment_backups", "inspect_environment_backup_policy"]

PROJECT_ENVIRONMENT_BACKUP_COVERAGE_ACTION_CODE_VALUES: set[ProjectEnvironmentBackupCoverageActionCode] = {
    "check_environment_backups",
    "inspect_environment_backup_policy",
}


def check_project_environment_backup_coverage_action_code(value: str) -> ProjectEnvironmentBackupCoverageActionCode:
    if value in PROJECT_ENVIRONMENT_BACKUP_COVERAGE_ACTION_CODE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_COVERAGE_ACTION_CODE_VALUES!r}"
    )
