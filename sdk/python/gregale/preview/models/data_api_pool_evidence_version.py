from typing import Literal

DataAPIPoolEvidenceVersion = Literal[1]

DATA_API_POOL_EVIDENCE_VERSION_VALUES: set[DataAPIPoolEvidenceVersion] = {
    1,
}


def check_data_api_pool_evidence_version(value: int) -> DataAPIPoolEvidenceVersion:
    if value in DATA_API_POOL_EVIDENCE_VERSION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DATA_API_POOL_EVIDENCE_VERSION_VALUES!r}")
