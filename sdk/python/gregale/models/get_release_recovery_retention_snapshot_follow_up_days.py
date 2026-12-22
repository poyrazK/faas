from typing import Literal

GetReleaseRecoveryRetentionSnapshotFollowUpDays = Literal[1, 3, 7]

GET_RELEASE_RECOVERY_RETENTION_SNAPSHOT_FOLLOW_UP_DAYS_VALUES: set[GetReleaseRecoveryRetentionSnapshotFollowUpDays] = {
    1,
    3,
    7,
}


def check_get_release_recovery_retention_snapshot_follow_up_days(
    value: int,
) -> GetReleaseRecoveryRetentionSnapshotFollowUpDays:
    if value in GET_RELEASE_RECOVERY_RETENTION_SNAPSHOT_FOLLOW_UP_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {GET_RELEASE_RECOVERY_RETENTION_SNAPSHOT_FOLLOW_UP_DAYS_VALUES!r}"
    )
