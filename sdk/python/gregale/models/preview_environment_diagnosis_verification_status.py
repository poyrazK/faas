from typing import Literal

PreviewEnvironmentDiagnosisVerificationStatus = Literal["failed", "pending", "unavailable", "verified"]

PREVIEW_ENVIRONMENT_DIAGNOSIS_VERIFICATION_STATUS_VALUES: set[PreviewEnvironmentDiagnosisVerificationStatus] = {
    "failed",
    "pending",
    "unavailable",
    "verified",
}


def check_preview_environment_diagnosis_verification_status(
    value: str,
) -> PreviewEnvironmentDiagnosisVerificationStatus:
    if value in PREVIEW_ENVIRONMENT_DIAGNOSIS_VERIFICATION_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PREVIEW_ENVIRONMENT_DIAGNOSIS_VERIFICATION_STATUS_VALUES!r}"
    )
