from typing import Literal

ReleaseDiffAPIContractStatus = Literal["complete", "partial", "unavailable"]

RELEASE_DIFF_API_CONTRACT_STATUS_VALUES: set[ReleaseDiffAPIContractStatus] = {
    "complete",
    "partial",
    "unavailable",
}


def check_release_diff_api_contract_status(value: str) -> ReleaseDiffAPIContractStatus:
    if value in RELEASE_DIFF_API_CONTRACT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_API_CONTRACT_STATUS_VALUES!r}")
