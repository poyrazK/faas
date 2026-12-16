from typing import Literal

PostgresMigrationTrafficFileStatus = Literal["failed", "passed", "unmeasured"]

POSTGRES_MIGRATION_TRAFFIC_FILE_STATUS_VALUES: set[PostgresMigrationTrafficFileStatus] = {
    "failed",
    "passed",
    "unmeasured",
}


def check_postgres_migration_traffic_file_status(value: str) -> PostgresMigrationTrafficFileStatus:
    if value in POSTGRES_MIGRATION_TRAFFIC_FILE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_TRAFFIC_FILE_STATUS_VALUES!r}")
