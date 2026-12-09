from typing import Literal

ManagedPostgresRecoveryBackupState = Literal[
    "cleanup_pending",
    "delivered_unverified",
    "delivery_unverifiable",
    "no_delivery",
    "verification_failed",
    "verification_running",
    "verified",
]

MANAGED_POSTGRES_RECOVERY_BACKUP_STATE_VALUES: set[ManagedPostgresRecoveryBackupState] = {
    "cleanup_pending",
    "delivered_unverified",
    "delivery_unverifiable",
    "no_delivery",
    "verification_failed",
    "verification_running",
    "verified",
}


def check_managed_postgres_recovery_backup_state(value: str) -> ManagedPostgresRecoveryBackupState:
    if value in MANAGED_POSTGRES_RECOVERY_BACKUP_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RECOVERY_BACKUP_STATE_VALUES!r}")
