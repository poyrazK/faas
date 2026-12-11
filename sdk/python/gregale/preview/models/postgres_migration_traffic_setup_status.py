from typing import Literal

PostgresMigrationTrafficSetupStatus = Literal[
    "checking", "disabled", "enabled", "invalid", "pending_base_merge", "unavailable"
]

POSTGRES_MIGRATION_TRAFFIC_SETUP_STATUS_VALUES: set[PostgresMigrationTrafficSetupStatus] = {
    "checking",
    "disabled",
    "enabled",
    "invalid",
    "pending_base_merge",
    "unavailable",
}


def check_postgres_migration_traffic_setup_status(value: str) -> PostgresMigrationTrafficSetupStatus:
    if value in POSTGRES_MIGRATION_TRAFFIC_SETUP_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_TRAFFIC_SETUP_STATUS_VALUES!r}")
