from typing import Literal

ReleaseDiffContractEvidenceSource = Literal["deployment_document", "deployment_snapshot", "unavailable"]

RELEASE_DIFF_CONTRACT_EVIDENCE_SOURCE_VALUES: set[ReleaseDiffContractEvidenceSource] = {
    "deployment_document",
    "deployment_snapshot",
    "unavailable",
}


def check_release_diff_contract_evidence_source(value: str) -> ReleaseDiffContractEvidenceSource:
    if value in RELEASE_DIFF_CONTRACT_EVIDENCE_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_CONTRACT_EVIDENCE_SOURCE_VALUES!r}")
