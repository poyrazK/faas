from typing import Literal

PostgresMigrationTrafficOutcome = Literal["measured", "not_measured"]

POSTGRES_MIGRATION_TRAFFIC_OUTCOME_VALUES: set[PostgresMigrationTrafficOutcome] = {
    "measured",
    "not_measured",
}


def check_postgres_migration_traffic_outcome(value: str) -> PostgresMigrationTrafficOutcome:
    if value in POSTGRES_MIGRATION_TRAFFIC_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_TRAFFIC_OUTCOME_VALUES!r}")
