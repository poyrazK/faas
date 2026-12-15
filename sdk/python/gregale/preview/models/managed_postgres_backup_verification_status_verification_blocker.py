from typing import Literal

ManagedPostgresBackupVerificationStatusVerificationBlocker = Literal["previous_verification_active"]

MANAGED_POSTGRES_BACKUP_VERIFICATION_STATUS_VERIFICATION_BLOCKER_VALUES: set[
    ManagedPostgresBackupVerificationStatusVerificationBlocker
] = {
    "previous_verification_active",
}


def check_managed_postgres_backup_verification_status_verification_blocker(
    value: str,
) -> ManagedPostgresBackupVerificationStatusVerificationBlocker:
    if value in MANAGED_POSTGRES_BACKUP_VERIFICATION_STATUS_VERIFICATION_BLOCKER_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_BACKUP_VERIFICATION_STATUS_VERIFICATION_BLOCKER_VALUES!r}"
    )
