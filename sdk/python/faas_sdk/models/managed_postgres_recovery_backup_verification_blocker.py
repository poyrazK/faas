from typing import Literal

ManagedPostgresRecoveryBackupVerificationBlocker = Literal["previous_verification_active"]

MANAGED_POSTGRES_RECOVERY_BACKUP_VERIFICATION_BLOCKER_VALUES: set[ManagedPostgresRecoveryBackupVerificationBlocker] = {
    "previous_verification_active",
}


def check_managed_postgres_recovery_backup_verification_blocker(
    value: str,
) -> ManagedPostgresRecoveryBackupVerificationBlocker:
    if value in MANAGED_POSTGRES_RECOVERY_BACKUP_VERIFICATION_BLOCKER_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RECOVERY_BACKUP_VERIFICATION_BLOCKER_VALUES!r}"
    )
