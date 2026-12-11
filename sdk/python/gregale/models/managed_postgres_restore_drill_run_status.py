from typing import Literal

ManagedPostgresRestoreDrillRunStatus = Literal["failed", "passed", "running"]

MANAGED_POSTGRES_RESTORE_DRILL_RUN_STATUS_VALUES: set[ManagedPostgresRestoreDrillRunStatus] = {
    "failed",
    "passed",
    "running",
}


def check_managed_postgres_restore_drill_run_status(value: str) -> ManagedPostgresRestoreDrillRunStatus:
    if value in MANAGED_POSTGRES_RESTORE_DRILL_RUN_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_DRILL_RUN_STATUS_VALUES!r}")
