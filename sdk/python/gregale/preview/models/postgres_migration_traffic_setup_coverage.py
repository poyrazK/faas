from typing import Literal

PostgresMigrationTrafficSetupCoverage = Literal["all_flagged"]

POSTGRES_MIGRATION_TRAFFIC_SETUP_COVERAGE_VALUES: set[PostgresMigrationTrafficSetupCoverage] = {
    "all_flagged",
}


def check_postgres_migration_traffic_setup_coverage(value: str) -> PostgresMigrationTrafficSetupCoverage:
    if value in POSTGRES_MIGRATION_TRAFFIC_SETUP_COVERAGE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_TRAFFIC_SETUP_COVERAGE_VALUES!r}")
