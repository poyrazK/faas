from typing import Literal

RetentionAlertSegmentKind = Literal["missing", "other", "value"]

RETENTION_ALERT_SEGMENT_KIND_VALUES: set[RetentionAlertSegmentKind] = {
    "missing",
    "other",
    "value",
}


def check_retention_alert_segment_kind(value: str) -> RetentionAlertSegmentKind:
    if value in RETENTION_ALERT_SEGMENT_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RETENTION_ALERT_SEGMENT_KIND_VALUES!r}")
