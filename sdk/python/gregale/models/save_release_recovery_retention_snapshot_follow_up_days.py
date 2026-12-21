from typing import Literal

SaveReleaseRecoveryRetentionSnapshotFollowUpDays = Literal[1, 3, 7]

SAVE_RELEASE_RECOVERY_RETENTION_SNAPSHOT_FOLLOW_UP_DAYS_VALUES: set[
    SaveReleaseRecoveryRetentionSnapshotFollowUpDays
] = {
    1,
    3,
    7,
}


def check_save_release_recovery_retention_snapshot_follow_up_days(
    value: int,
) -> SaveReleaseRecoveryRetentionSnapshotFollowUpDays:
    if value in SAVE_RELEASE_RECOVERY_RETENTION_SNAPSHOT_FOLLOW_UP_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {SAVE_RELEASE_RECOVERY_RETENTION_SNAPSHOT_FOLLOW_UP_DAYS_VALUES!r}"
    )
