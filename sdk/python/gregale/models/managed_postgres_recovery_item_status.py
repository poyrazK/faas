from typing import Literal

ManagedPostgresRecoveryItemStatus = Literal[
    "blocked", "failed", "missing", "not_applicable", "passed", "pending", "stale", "unavailable"
]

MANAGED_POSTGRES_RECOVERY_ITEM_STATUS_VALUES: set[ManagedPostgresRecoveryItemStatus] = {
    "blocked",
    "failed",
    "missing",
    "not_applicable",
    "passed",
    "pending",
    "stale",
    "unavailable",
}


def check_managed_postgres_recovery_item_status(value: str) -> ManagedPostgresRecoveryItemStatus:
    if value in MANAGED_POSTGRES_RECOVERY_ITEM_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RECOVERY_ITEM_STATUS_VALUES!r}")
