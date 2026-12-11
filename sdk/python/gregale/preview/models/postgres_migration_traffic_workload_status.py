from typing import Literal

PostgresMigrationTrafficWorkloadStatus = Literal["failed", "passed", "unmeasured"]

POSTGRES_MIGRATION_TRAFFIC_WORKLOAD_STATUS_VALUES: set[PostgresMigrationTrafficWorkloadStatus] = {
    "failed",
    "passed",
    "unmeasured",
}


def check_postgres_migration_traffic_workload_status(value: str) -> PostgresMigrationTrafficWorkloadStatus:
    if value in POSTGRES_MIGRATION_TRAFFIC_WORKLOAD_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_TRAFFIC_WORKLOAD_STATUS_VALUES!r}"
    )
