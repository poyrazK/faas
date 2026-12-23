from typing import Literal

RetentionAlertSnapshotPeriod = Literal["day", "week"]

RETENTION_ALERT_SNAPSHOT_PERIOD_VALUES: set[RetentionAlertSnapshotPeriod] = {
    "day",
    "week",
}


def check_retention_alert_snapshot_period(value: str) -> RetentionAlertSnapshotPeriod:
    if value in RETENTION_ALERT_SNAPSHOT_PERIOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RETENTION_ALERT_SNAPSHOT_PERIOD_VALUES!r}")
