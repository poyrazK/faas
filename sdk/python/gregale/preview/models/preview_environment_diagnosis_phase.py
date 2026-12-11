from typing import Literal

PreviewEnvironmentDiagnosisPhase = Literal["building", "closed", "failed", "live"]

PREVIEW_ENVIRONMENT_DIAGNOSIS_PHASE_VALUES: set[PreviewEnvironmentDiagnosisPhase] = {
    "building",
    "closed",
    "failed",
    "live",
}


def check_preview_environment_diagnosis_phase(value: str) -> PreviewEnvironmentDiagnosisPhase:
    if value in PREVIEW_ENVIRONMENT_DIAGNOSIS_PHASE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_ENVIRONMENT_DIAGNOSIS_PHASE_VALUES!r}")
