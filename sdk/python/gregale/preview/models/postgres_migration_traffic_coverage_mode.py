from typing import Literal

PostgresMigrationTrafficCoverageMode = Literal["all_flagged"]

POSTGRES_MIGRATION_TRAFFIC_COVERAGE_MODE_VALUES: set[PostgresMigrationTrafficCoverageMode] = {
    "all_flagged",
}


def check_postgres_migration_traffic_coverage_mode(value: str) -> PostgresMigrationTrafficCoverageMode:
    if value in POSTGRES_MIGRATION_TRAFFIC_COVERAGE_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_TRAFFIC_COVERAGE_MODE_VALUES!r}")
