from typing import Literal

ManagedPostgresRecoveryAlertEmailStatus = Literal["failed", "pending", "sent", "skipped"]

MANAGED_POSTGRES_RECOVERY_ALERT_EMAIL_STATUS_VALUES: set[ManagedPostgresRecoveryAlertEmailStatus] = {
    "failed",
    "pending",
    "sent",
    "skipped",
}


def check_managed_postgres_recovery_alert_email_status(value: str) -> ManagedPostgresRecoveryAlertEmailStatus:
    if value in MANAGED_POSTGRES_RECOVERY_ALERT_EMAIL_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RECOVERY_ALERT_EMAIL_STATUS_VALUES!r}"
    )
