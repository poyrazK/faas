from typing import Literal

CompareReleaseRecoveryValidationRetentionFollowUpDays = Literal[1, 3, 7]

COMPARE_RELEASE_RECOVERY_VALIDATION_RETENTION_FOLLOW_UP_DAYS_VALUES: set[
    CompareReleaseRecoveryValidationRetentionFollowUpDays
] = {
    1,
    3,
    7,
}


def check_compare_release_recovery_validation_retention_follow_up_days(
    value: int,
) -> CompareReleaseRecoveryValidationRetentionFollowUpDays:
    if value in COMPARE_RELEASE_RECOVERY_VALIDATION_RETENTION_FOLLOW_UP_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {COMPARE_RELEASE_RECOVERY_VALIDATION_RETENTION_FOLLOW_UP_DAYS_VALUES!r}"
    )
