from typing import Literal

PostgresMigrationTrafficSampleStatus = Literal[
    "completed", "failed", "lock_timeout", "lock_unavailable", "query_canceled", "statement_timeout"
]

POSTGRES_MIGRATION_TRAFFIC_SAMPLE_STATUS_VALUES: set[PostgresMigrationTrafficSampleStatus] = {
    "completed",
    "failed",
    "lock_timeout",
    "lock_unavailable",
    "query_canceled",
    "statement_timeout",
}


def check_postgres_migration_traffic_sample_status(value: str) -> PostgresMigrationTrafficSampleStatus:
    if value in POSTGRES_MIGRATION_TRAFFIC_SAMPLE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_TRAFFIC_SAMPLE_STATUS_VALUES!r}")
