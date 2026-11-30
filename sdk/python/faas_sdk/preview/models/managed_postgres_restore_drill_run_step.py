from typing import Literal

ManagedPostgresRestoreDrillRunStep = Literal["check", "cleanup", "complete", "restore"]

MANAGED_POSTGRES_RESTORE_DRILL_RUN_STEP_VALUES: set[ManagedPostgresRestoreDrillRunStep] = {
    "check",
    "cleanup",
    "complete",
    "restore",
}


def check_managed_postgres_restore_drill_run_step(value: str) -> ManagedPostgresRestoreDrillRunStep:
    if value in MANAGED_POSTGRES_RESTORE_DRILL_RUN_STEP_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_DRILL_RUN_STEP_VALUES!r}")
