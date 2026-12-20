from typing import Literal

PostgresMigrationRehearsalStatus = Literal["expired", "failed", "passed", "queued", "running"]

POSTGRES_MIGRATION_REHEARSAL_STATUS_VALUES: set[PostgresMigrationRehearsalStatus] = {
    "expired",
    "failed",
    "passed",
    "queued",
    "running",
}


def check_postgres_migration_rehearsal_status(value: str) -> PostgresMigrationRehearsalStatus:
    if value in POSTGRES_MIGRATION_REHEARSAL_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_REHEARSAL_STATUS_VALUES!r}")
