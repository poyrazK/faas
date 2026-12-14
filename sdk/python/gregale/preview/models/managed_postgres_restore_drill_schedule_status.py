from typing import Literal

ManagedPostgresRestoreDrillScheduleStatus = Literal["blocked", "disabled", "scheduled"]

MANAGED_POSTGRES_RESTORE_DRILL_SCHEDULE_STATUS_VALUES: set[ManagedPostgresRestoreDrillScheduleStatus] = {
    "blocked",
    "disabled",
    "scheduled",
}


def check_managed_postgres_restore_drill_schedule_status(value: str) -> ManagedPostgresRestoreDrillScheduleStatus:
    if value in MANAGED_POSTGRES_RESTORE_DRILL_SCHEDULE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_DRILL_SCHEDULE_STATUS_VALUES!r}"
    )
