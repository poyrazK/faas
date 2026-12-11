from typing import Literal

ManagedPostgresRecoveryAlertCondition = Literal[
    "backup_cleanup_stalled", "backup_failed", "backup_overdue", "blocked", "failed", "stale"
]

MANAGED_POSTGRES_RECOVERY_ALERT_CONDITION_VALUES: set[ManagedPostgresRecoveryAlertCondition] = {
    "backup_cleanup_stalled",
    "backup_failed",
    "backup_overdue",
    "blocked",
    "failed",
    "stale",
}


def check_managed_postgres_recovery_alert_condition(value: str) -> ManagedPostgresRecoveryAlertCondition:
    if value in MANAGED_POSTGRES_RECOVERY_ALERT_CONDITION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RECOVERY_ALERT_CONDITION_VALUES!r}")
