from typing import Literal

ReleaseRetentionCaptureFollowUpDays = Literal[1, 3, 7]

RELEASE_RETENTION_CAPTURE_FOLLOW_UP_DAYS_VALUES: set[ReleaseRetentionCaptureFollowUpDays] = {
    1,
    3,
    7,
}


def check_release_retention_capture_follow_up_days(value: int) -> ReleaseRetentionCaptureFollowUpDays:
    if value in RELEASE_RETENTION_CAPTURE_FOLLOW_UP_DAYS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_RETENTION_CAPTURE_FOLLOW_UP_DAYS_VALUES!r}")
