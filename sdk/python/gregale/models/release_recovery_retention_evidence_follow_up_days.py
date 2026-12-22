from typing import Literal

ReleaseRecoveryRetentionEvidenceFollowUpDays = Literal[1, 3, 7]

RELEASE_RECOVERY_RETENTION_EVIDENCE_FOLLOW_UP_DAYS_VALUES: set[ReleaseRecoveryRetentionEvidenceFollowUpDays] = {
    1,
    3,
    7,
}


def check_release_recovery_retention_evidence_follow_up_days(
    value: int,
) -> ReleaseRecoveryRetentionEvidenceFollowUpDays:
    if value in RELEASE_RECOVERY_RETENTION_EVIDENCE_FOLLOW_UP_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_RECOVERY_RETENTION_EVIDENCE_FOLLOW_UP_DAYS_VALUES!r}"
    )
