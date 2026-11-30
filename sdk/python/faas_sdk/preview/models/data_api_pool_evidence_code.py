from typing import Literal

DataAPIPoolEvidenceCode = Literal[
    "data_api_pool_binding_unverified",
    "data_api_pool_configuration_unverified",
    "data_api_pool_observations_conflict",
    "data_api_pool_observations_incomplete",
    "data_api_pool_observed",
    "data_api_pool_serving_release_unverified",
]

DATA_API_POOL_EVIDENCE_CODE_VALUES: set[DataAPIPoolEvidenceCode] = {
    "data_api_pool_binding_unverified",
    "data_api_pool_configuration_unverified",
    "data_api_pool_observations_conflict",
    "data_api_pool_observations_incomplete",
    "data_api_pool_observed",
    "data_api_pool_serving_release_unverified",
}


def check_data_api_pool_evidence_code(value: str) -> DataAPIPoolEvidenceCode:
    if value in DATA_API_POOL_EVIDENCE_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DATA_API_POOL_EVIDENCE_CODE_VALUES!r}")
