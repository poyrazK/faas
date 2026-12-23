from typing import Literal

ReleaseRecoveryValidationAssessmentStatus = Literal["insufficient_data", "target_met", "target_missed"]

RELEASE_RECOVERY_VALIDATION_ASSESSMENT_STATUS_VALUES: set[ReleaseRecoveryValidationAssessmentStatus] = {
    "insufficient_data",
    "target_met",
    "target_missed",
}


def check_release_recovery_validation_assessment_status(value: str) -> ReleaseRecoveryValidationAssessmentStatus:
    if value in RELEASE_RECOVERY_VALIDATION_ASSESSMENT_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_RECOVERY_VALIDATION_ASSESSMENT_STATUS_VALUES!r}"
    )
