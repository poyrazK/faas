from typing import Literal

ReleaseCauseEvidenceKind = Literal["error_file", "error_line", "only_change", "route_file"]

RELEASE_CAUSE_EVIDENCE_KIND_VALUES: set[ReleaseCauseEvidenceKind] = {
    "error_file",
    "error_line",
    "only_change",
    "route_file",
}


def check_release_cause_evidence_kind(value: str) -> ReleaseCauseEvidenceKind:
    if value in RELEASE_CAUSE_EVIDENCE_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_CAUSE_EVIDENCE_KIND_VALUES!r}")
