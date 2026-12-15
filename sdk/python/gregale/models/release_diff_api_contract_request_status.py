from typing import Literal

ReleaseDiffAPIContractRequestStatus = Literal["complete", "partial", "unavailable"]

RELEASE_DIFF_API_CONTRACT_REQUEST_STATUS_VALUES: set[ReleaseDiffAPIContractRequestStatus] = {
    "complete",
    "partial",
    "unavailable",
}


def check_release_diff_api_contract_request_status(value: str) -> ReleaseDiffAPIContractRequestStatus:
    if value in RELEASE_DIFF_API_CONTRACT_REQUEST_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_API_CONTRACT_REQUEST_STATUS_VALUES!r}")
