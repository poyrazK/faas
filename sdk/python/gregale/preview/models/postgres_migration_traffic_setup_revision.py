from typing import Literal

PostgresMigrationTrafficSetupRevision = Literal["base", "head"]

POSTGRES_MIGRATION_TRAFFIC_SETUP_REVISION_VALUES: set[PostgresMigrationTrafficSetupRevision] = {
    "base",
    "head",
}


def check_postgres_migration_traffic_setup_revision(value: str) -> PostgresMigrationTrafficSetupRevision:
    if value in POSTGRES_MIGRATION_TRAFFIC_SETUP_REVISION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_TRAFFIC_SETUP_REVISION_VALUES!r}")
