from typing import Literal

ProjectEnvironmentBackupNextStepKind = Literal[
    "inspect_backup_evidence",
    "inspect_delivery",
    "inspect_verification_failure",
    "refresh_delivery",
    "verify_current_archive",
    "wait_for_automatic_verification",
    "wait_for_cleanup",
    "wait_for_verification",
]

PROJECT_ENVIRONMENT_BACKUP_NEXT_STEP_KIND_VALUES: set[ProjectEnvironmentBackupNextStepKind] = {
    "inspect_backup_evidence",
    "inspect_delivery",
    "inspect_verification_failure",
    "refresh_delivery",
    "verify_current_archive",
    "wait_for_automatic_verification",
    "wait_for_cleanup",
    "wait_for_verification",
}


def check_project_environment_backup_next_step_kind(value: str) -> ProjectEnvironmentBackupNextStepKind:
    if value in PROJECT_ENVIRONMENT_BACKUP_NEXT_STEP_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_NEXT_STEP_KIND_VALUES!r}")
