from typing import Literal

DataAPIPoolEvidenceStatus = Literal["observed", "unknown"]

DATA_API_POOL_EVIDENCE_STATUS_VALUES: set[DataAPIPoolEvidenceStatus] = {
    "observed",
    "unknown",
}


def check_data_api_pool_evidence_status(value: str) -> DataAPIPoolEvidenceStatus:
    if value in DATA_API_POOL_EVIDENCE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DATA_API_POOL_EVIDENCE_STATUS_VALUES!r}")
