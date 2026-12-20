from typing import Literal

PostgresMigrationLockRiskCode = Literal[
    "column_type_change_may_rewrite", "index_build_blocks_writes", "migration_lock_analysis_unavailable"
]

POSTGRES_MIGRATION_LOCK_RISK_CODE_VALUES: set[PostgresMigrationLockRiskCode] = {
    "column_type_change_may_rewrite",
    "index_build_blocks_writes",
    "migration_lock_analysis_unavailable",
}


def check_postgres_migration_lock_risk_code(value: str) -> PostgresMigrationLockRiskCode:
    if value in POSTGRES_MIGRATION_LOCK_RISK_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_LOCK_RISK_CODE_VALUES!r}")
