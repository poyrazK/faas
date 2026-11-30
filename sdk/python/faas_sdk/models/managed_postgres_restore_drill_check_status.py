from typing import Literal

ManagedPostgresRestoreDrillCheckStatus = Literal["failed", "missing", "passed", "pending", "stale", "unavailable"]

MANAGED_POSTGRES_RESTORE_DRILL_CHECK_STATUS_VALUES: set[ManagedPostgresRestoreDrillCheckStatus] = {
    "failed",
    "missing",
    "passed",
    "pending",
    "stale",
    "unavailable",
}


def check_managed_postgres_restore_drill_check_status(value: str) -> ManagedPostgresRestoreDrillCheckStatus:
    if value in MANAGED_POSTGRES_RESTORE_DRILL_CHECK_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_DRILL_CHECK_STATUS_VALUES!r}"
    )
