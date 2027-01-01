from typing import Literal

ReleaseCauseSuspectConfidence = Literal["high", "low", "medium"]

RELEASE_CAUSE_SUSPECT_CONFIDENCE_VALUES: set[ReleaseCauseSuspectConfidence] = {
    "high",
    "low",
    "medium",
}


def check_release_cause_suspect_confidence(value: str) -> ReleaseCauseSuspectConfidence:
    if value in RELEASE_CAUSE_SUSPECT_CONFIDENCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_CAUSE_SUSPECT_CONFIDENCE_VALUES!r}")
