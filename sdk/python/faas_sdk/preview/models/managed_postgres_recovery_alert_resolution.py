from typing import Literal

ManagedPostgresRecoveryAlertResolution = Literal[
    "condition_cleared", "monitoring_disabled", "source_changed", "verified"
]

MANAGED_POSTGRES_RECOVERY_ALERT_RESOLUTION_VALUES: set[ManagedPostgresRecoveryAlertResolution] = {
    "condition_cleared",
    "monitoring_disabled",
    "source_changed",
    "verified",
}


def check_managed_postgres_recovery_alert_resolution(value: str) -> ManagedPostgresRecoveryAlertResolution:
    if value in MANAGED_POSTGRES_RECOVERY_ALERT_RESOLUTION_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RECOVERY_ALERT_RESOLUTION_VALUES!r}"
    )
