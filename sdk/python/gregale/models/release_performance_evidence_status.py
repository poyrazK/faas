from typing import Literal

ReleasePerformanceEvidenceStatus = Literal["available", "insufficient_evidence", "no_complete_minutes"]

RELEASE_PERFORMANCE_EVIDENCE_STATUS_VALUES: set[ReleasePerformanceEvidenceStatus] = {
    "available",
    "insufficient_evidence",
    "no_complete_minutes",
}


def check_release_performance_evidence_status(value: str) -> ReleasePerformanceEvidenceStatus:
    if value in RELEASE_PERFORMANCE_EVIDENCE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_PERFORMANCE_EVIDENCE_STATUS_VALUES!r}")
