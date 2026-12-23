from typing import Literal

ScheduleReleaseRecoveryRetentionFollowUpDays = Literal[1, 3, 7]

SCHEDULE_RELEASE_RECOVERY_RETENTION_FOLLOW_UP_DAYS_VALUES: set[ScheduleReleaseRecoveryRetentionFollowUpDays] = {
    1,
    3,
    7,
}


def check_schedule_release_recovery_retention_follow_up_days(
    value: int,
) -> ScheduleReleaseRecoveryRetentionFollowUpDays:
    if value in SCHEDULE_RELEASE_RECOVERY_RETENTION_FOLLOW_UP_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {SCHEDULE_RELEASE_RECOVERY_RETENTION_FOLLOW_UP_DAYS_VALUES!r}"
    )
