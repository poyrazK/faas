from typing import Literal

OrgCompareReleaseRecoveryValidationRetentionFollowUpDays = Literal[1, 3, 7]

ORG_COMPARE_RELEASE_RECOVERY_VALIDATION_RETENTION_FOLLOW_UP_DAYS_VALUES: set[
    OrgCompareReleaseRecoveryValidationRetentionFollowUpDays
] = {
    1,
    3,
    7,
}


def check_org_compare_release_recovery_validation_retention_follow_up_days(
    value: int,
) -> OrgCompareReleaseRecoveryValidationRetentionFollowUpDays:
    if value in ORG_COMPARE_RELEASE_RECOVERY_VALIDATION_RETENTION_FOLLOW_UP_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {ORG_COMPARE_RELEASE_RECOVERY_VALIDATION_RETENTION_FOLLOW_UP_DAYS_VALUES!r}"
    )
