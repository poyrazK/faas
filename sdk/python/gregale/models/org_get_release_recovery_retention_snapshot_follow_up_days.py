from typing import Literal

OrgGetReleaseRecoveryRetentionSnapshotFollowUpDays = Literal[1, 3, 7]

ORG_GET_RELEASE_RECOVERY_RETENTION_SNAPSHOT_FOLLOW_UP_DAYS_VALUES: set[
    OrgGetReleaseRecoveryRetentionSnapshotFollowUpDays
] = {
    1,
    3,
    7,
}


def check_org_get_release_recovery_retention_snapshot_follow_up_days(
    value: int,
) -> OrgGetReleaseRecoveryRetentionSnapshotFollowUpDays:
    if value in ORG_GET_RELEASE_RECOVERY_RETENTION_SNAPSHOT_FOLLOW_UP_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {ORG_GET_RELEASE_RECOVERY_RETENTION_SNAPSHOT_FOLLOW_UP_DAYS_VALUES!r}"
    )
