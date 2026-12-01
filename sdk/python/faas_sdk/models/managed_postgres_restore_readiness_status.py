from typing import Literal

ManagedPostgresRestoreReadinessStatus = Literal["available", "limited", "unavailable", "unknown"]

MANAGED_POSTGRES_RESTORE_READINESS_STATUS_VALUES: set[ManagedPostgresRestoreReadinessStatus] = {
    "available",
    "limited",
    "unavailable",
    "unknown",
}


def check_managed_postgres_restore_readiness_status(value: str) -> ManagedPostgresRestoreReadinessStatus:
    if value in MANAGED_POSTGRES_RESTORE_READINESS_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_READINESS_STATUS_VALUES!r}")
