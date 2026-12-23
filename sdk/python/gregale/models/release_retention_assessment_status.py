from typing import Literal

ReleaseRetentionAssessmentStatus = Literal["insufficient_data", "target_met", "target_missed"]

RELEASE_RETENTION_ASSESSMENT_STATUS_VALUES: set[ReleaseRetentionAssessmentStatus] = {
    "insufficient_data",
    "target_met",
    "target_missed",
}


def check_release_retention_assessment_status(value: str) -> ReleaseRetentionAssessmentStatus:
    if value in RELEASE_RETENTION_ASSESSMENT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_RETENTION_ASSESSMENT_STATUS_VALUES!r}")
