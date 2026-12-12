from typing import Literal

ProjectEnvironmentBackupCheckResponseMaxAgeSource = Literal["explicit", "policy"]

PROJECT_ENVIRONMENT_BACKUP_CHECK_RESPONSE_MAX_AGE_SOURCE_VALUES: set[
    ProjectEnvironmentBackupCheckResponseMaxAgeSource
] = {
    "explicit",
    "policy",
}


def check_project_environment_backup_check_response_max_age_source(
    value: str,
) -> ProjectEnvironmentBackupCheckResponseMaxAgeSource:
    if value in PROJECT_ENVIRONMENT_BACKUP_CHECK_RESPONSE_MAX_AGE_SOURCE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_CHECK_RESPONSE_MAX_AGE_SOURCE_VALUES!r}"
    )
