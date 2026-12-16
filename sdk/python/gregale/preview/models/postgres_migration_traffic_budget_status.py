from typing import Literal

PostgresMigrationTrafficBudgetStatus = Literal["failed", "insufficient_evidence", "passed", "pending"]

POSTGRES_MIGRATION_TRAFFIC_BUDGET_STATUS_VALUES: set[PostgresMigrationTrafficBudgetStatus] = {
    "failed",
    "insufficient_evidence",
    "passed",
    "pending",
}


def check_postgres_migration_traffic_budget_status(value: str) -> PostgresMigrationTrafficBudgetStatus:
    if value in POSTGRES_MIGRATION_TRAFFIC_BUDGET_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_TRAFFIC_BUDGET_STATUS_VALUES!r}")
