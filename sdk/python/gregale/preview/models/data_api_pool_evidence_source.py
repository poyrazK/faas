from typing import Literal

DataAPIPoolEvidenceSource = Literal["data_api_runtime_report"]

DATA_API_POOL_EVIDENCE_SOURCE_VALUES: set[DataAPIPoolEvidenceSource] = {
    "data_api_runtime_report",
}


def check_data_api_pool_evidence_source(value: str) -> DataAPIPoolEvidenceSource:
    if value in DATA_API_POOL_EVIDENCE_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DATA_API_POOL_EVIDENCE_SOURCE_VALUES!r}")
