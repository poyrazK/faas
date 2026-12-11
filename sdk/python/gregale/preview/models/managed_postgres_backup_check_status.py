from typing import Literal

ManagedPostgresBackupCheckStatus = Literal[
    "cleanup_pending", "failed", "missing", "passed", "pending", "stale", "unavailable", "unverified"
]

MANAGED_POSTGRES_BACKUP_CHECK_STATUS_VALUES: set[ManagedPostgresBackupCheckStatus] = {
    "cleanup_pending",
    "failed",
    "missing",
    "passed",
    "pending",
    "stale",
    "unavailable",
    "unverified",
}


def check_managed_postgres_backup_check_status(value: str) -> ManagedPostgresBackupCheckStatus:
    if value in MANAGED_POSTGRES_BACKUP_CHECK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_BACKUP_CHECK_STATUS_VALUES!r}")
