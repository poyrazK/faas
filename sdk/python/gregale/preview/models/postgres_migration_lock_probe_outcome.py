from typing import Literal

PostgresMigrationLockProbeOutcome = Literal["contention_observed", "no_contention_observed", "skipped"]

POSTGRES_MIGRATION_LOCK_PROBE_OUTCOME_VALUES: set[PostgresMigrationLockProbeOutcome] = {
    "contention_observed",
    "no_contention_observed",
    "skipped",
}


def check_postgres_migration_lock_probe_outcome(value: str) -> PostgresMigrationLockProbeOutcome:
    if value in POSTGRES_MIGRATION_LOCK_PROBE_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_LOCK_PROBE_OUTCOME_VALUES!r}")
