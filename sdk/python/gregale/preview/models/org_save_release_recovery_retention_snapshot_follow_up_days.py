from typing import Literal

OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays = Literal[1, 3, 7]

ORG_SAVE_RELEASE_RECOVERY_RETENTION_SNAPSHOT_FOLLOW_UP_DAYS_VALUES: set[
    OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays
] = {
    1,
    3,
    7,
}


def check_org_save_release_recovery_retention_snapshot_follow_up_days(
    value: int,
) -> OrgSaveReleaseRecoveryRetentionSnapshotFollowUpDays:
    if value in ORG_SAVE_RELEASE_RECOVERY_RETENTION_SNAPSHOT_FOLLOW_UP_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {ORG_SAVE_RELEASE_RECOVERY_RETENTION_SNAPSHOT_FOLLOW_UP_DAYS_VALUES!r}"
    )
