from typing import Literal

ManagedPostgresRestoreDrillPlanStatus = Literal["blocked", "ready", "unknown"]

MANAGED_POSTGRES_RESTORE_DRILL_PLAN_STATUS_VALUES: set[ManagedPostgresRestoreDrillPlanStatus] = {
    "blocked",
    "ready",
    "unknown",
}


def check_managed_postgres_restore_drill_plan_status(value: str) -> ManagedPostgresRestoreDrillPlanStatus:
    if value in MANAGED_POSTGRES_RESTORE_DRILL_PLAN_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_DRILL_PLAN_STATUS_VALUES!r}"
    )
