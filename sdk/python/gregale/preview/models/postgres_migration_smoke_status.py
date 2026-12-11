from typing import Literal

PostgresMigrationSmokeStatus = Literal["failed", "passed"]

POSTGRES_MIGRATION_SMOKE_STATUS_VALUES: set[PostgresMigrationSmokeStatus] = {
    "failed",
    "passed",
}


def check_postgres_migration_smoke_status(value: str) -> PostgresMigrationSmokeStatus:
    if value in POSTGRES_MIGRATION_SMOKE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_SMOKE_STATUS_VALUES!r}")
