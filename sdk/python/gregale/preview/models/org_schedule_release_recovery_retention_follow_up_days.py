from typing import Literal

OrgScheduleReleaseRecoveryRetentionFollowUpDays = Literal[1, 3, 7]

ORG_SCHEDULE_RELEASE_RECOVERY_RETENTION_FOLLOW_UP_DAYS_VALUES: set[OrgScheduleReleaseRecoveryRetentionFollowUpDays] = {
    1,
    3,
    7,
}


def check_org_schedule_release_recovery_retention_follow_up_days(
    value: int,
) -> OrgScheduleReleaseRecoveryRetentionFollowUpDays:
    if value in ORG_SCHEDULE_RELEASE_RECOVERY_RETENTION_FOLLOW_UP_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {ORG_SCHEDULE_RELEASE_RECOVERY_RETENTION_FOLLOW_UP_DAYS_VALUES!r}"
    )
