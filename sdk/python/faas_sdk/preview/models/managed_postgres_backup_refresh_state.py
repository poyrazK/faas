from typing import Literal

ManagedPostgresBackupRefreshState = Literal[
    "awaiting_verification", "cleaning_up", "delivering", "exporting", "failed", "passed", "verifying"
]

MANAGED_POSTGRES_BACKUP_REFRESH_STATE_VALUES: set[ManagedPostgresBackupRefreshState] = {
    "awaiting_verification",
    "cleaning_up",
    "delivering",
    "exporting",
    "failed",
    "passed",
    "verifying",
}


def check_managed_postgres_backup_refresh_state(value: str) -> ManagedPostgresBackupRefreshState:
    if value in MANAGED_POSTGRES_BACKUP_REFRESH_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_BACKUP_REFRESH_STATE_VALUES!r}")
