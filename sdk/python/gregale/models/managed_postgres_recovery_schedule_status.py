from typing import Literal

ManagedPostgresRecoveryScheduleStatus = Literal["blocked", "scheduled"]

MANAGED_POSTGRES_RECOVERY_SCHEDULE_STATUS_VALUES: set[ManagedPostgresRecoveryScheduleStatus] = {
    "blocked",
    "scheduled",
}


def check_managed_postgres_recovery_schedule_status(value: str) -> ManagedPostgresRecoveryScheduleStatus:
    if value in MANAGED_POSTGRES_RECOVERY_SCHEDULE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RECOVERY_SCHEDULE_STATUS_VALUES!r}")
