from typing import Literal

ReleaseDiffConfigEvidenceSource = Literal["inferred_from_history", "recorded_at_startup", "unavailable"]

RELEASE_DIFF_CONFIG_EVIDENCE_SOURCE_VALUES: set[ReleaseDiffConfigEvidenceSource] = {
    "inferred_from_history",
    "recorded_at_startup",
    "unavailable",
}


def check_release_diff_config_evidence_source(value: str) -> ReleaseDiffConfigEvidenceSource:
    if value in RELEASE_DIFF_CONFIG_EVIDENCE_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_CONFIG_EVIDENCE_SOURCE_VALUES!r}")
