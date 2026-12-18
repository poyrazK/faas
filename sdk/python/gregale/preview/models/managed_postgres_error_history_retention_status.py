from typing import Literal

ManagedPostgresErrorHistoryRetentionStatus = Literal["expired", "partial", "pending", "retained"]

MANAGED_POSTGRES_ERROR_HISTORY_RETENTION_STATUS_VALUES: set[ManagedPostgresErrorHistoryRetentionStatus] = {
    "expired",
    "partial",
    "pending",
    "retained",
}


def check_managed_postgres_error_history_retention_status(value: str) -> ManagedPostgresErrorHistoryRetentionStatus:
    if value in MANAGED_POSTGRES_ERROR_HISTORY_RETENTION_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_ERROR_HISTORY_RETENTION_STATUS_VALUES!r}"
    )
