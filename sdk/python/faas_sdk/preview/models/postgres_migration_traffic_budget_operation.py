from typing import Literal

PostgresMigrationTrafficBudgetOperation = Literal["read", "write"]

POSTGRES_MIGRATION_TRAFFIC_BUDGET_OPERATION_VALUES: set[PostgresMigrationTrafficBudgetOperation] = {
    "read",
    "write",
}


def check_postgres_migration_traffic_budget_operation(value: str) -> PostgresMigrationTrafficBudgetOperation:
    if value in POSTGRES_MIGRATION_TRAFFIC_BUDGET_OPERATION_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_TRAFFIC_BUDGET_OPERATION_VALUES!r}"
    )
