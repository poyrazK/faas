from typing import Literal

RetentionFollowUpProgressStatus = Literal["complete", "observing", "unavailable"]

RETENTION_FOLLOW_UP_PROGRESS_STATUS_VALUES: set[RetentionFollowUpProgressStatus] = {
    "complete",
    "observing",
    "unavailable",
}


def check_retention_follow_up_progress_status(value: str) -> RetentionFollowUpProgressStatus:
    if value in RETENTION_FOLLOW_UP_PROGRESS_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RETENTION_FOLLOW_UP_PROGRESS_STATUS_VALUES!r}")
