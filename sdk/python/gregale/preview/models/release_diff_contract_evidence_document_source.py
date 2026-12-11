from typing import Literal

ReleaseDiffContractEvidenceDocumentSource = Literal["cold_boot", "manual_upload"]

RELEASE_DIFF_CONTRACT_EVIDENCE_DOCUMENT_SOURCE_VALUES: set[ReleaseDiffContractEvidenceDocumentSource] = {
    "cold_boot",
    "manual_upload",
}


def check_release_diff_contract_evidence_document_source(value: str) -> ReleaseDiffContractEvidenceDocumentSource:
    if value in RELEASE_DIFF_CONTRACT_EVIDENCE_DOCUMENT_SOURCE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_CONTRACT_EVIDENCE_DOCUMENT_SOURCE_VALUES!r}"
    )
