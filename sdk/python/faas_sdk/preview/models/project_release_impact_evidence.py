from typing import Literal

ProjectReleaseImpactEvidence = Literal[
    "complete", "not_applicable", "partial", "unavailable"
]

PROJECT_RELEASE_IMPACT_EVIDENCE_VALUES: set[ProjectReleaseImpactEvidence] = {
    "complete",
    "not_applicable",
    "partial",
    "unavailable",
}


def check_project_release_impact_evidence(value: str) -> ProjectReleaseImpactEvidence:
    if value in PROJECT_RELEASE_IMPACT_EVIDENCE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_IMPACT_EVIDENCE_VALUES!r}"
    )
