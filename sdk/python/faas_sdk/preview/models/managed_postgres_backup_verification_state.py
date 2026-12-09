from typing import Literal

ManagedPostgresBackupVerificationState = Literal["checking", "cleaning_up", "failed", "passed", "queued", "restoring"]

MANAGED_POSTGRES_BACKUP_VERIFICATION_STATE_VALUES: set[ManagedPostgresBackupVerificationState] = {
    "checking",
    "cleaning_up",
    "failed",
    "passed",
    "queued",
    "restoring",
}


def check_managed_postgres_backup_verification_state(value: str) -> ManagedPostgresBackupVerificationState:
    if value in MANAGED_POSTGRES_BACKUP_VERIFICATION_STATE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_BACKUP_VERIFICATION_STATE_VALUES!r}"
    )
