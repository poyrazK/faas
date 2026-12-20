from typing import Literal

RetentionAlertSnapshotTransition = Literal["fired"]

RETENTION_ALERT_SNAPSHOT_TRANSITION_VALUES: set[RetentionAlertSnapshotTransition] = {
    "fired",
}


def check_retention_alert_snapshot_transition(value: str) -> RetentionAlertSnapshotTransition:
    if value in RETENTION_ALERT_SNAPSHOT_TRANSITION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RETENTION_ALERT_SNAPSHOT_TRANSITION_VALUES!r}")
