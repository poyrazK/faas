from typing import Literal

RetentionAlertSnapshotUnit = Literal["customer", "subject"]

RETENTION_ALERT_SNAPSHOT_UNIT_VALUES: set[RetentionAlertSnapshotUnit] = {
    "customer",
    "subject",
}


def check_retention_alert_snapshot_unit(value: str) -> RetentionAlertSnapshotUnit:
    if value in RETENTION_ALERT_SNAPSHOT_UNIT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RETENTION_ALERT_SNAPSHOT_UNIT_VALUES!r}")
