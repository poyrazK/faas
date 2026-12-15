from typing import Literal

ReleaseDiffContractFindingSide = Literal["baseline", "target"]

RELEASE_DIFF_CONTRACT_FINDING_SIDE_VALUES: set[ReleaseDiffContractFindingSide] = {
    "baseline",
    "target",
}


def check_release_diff_contract_finding_side(value: str) -> ReleaseDiffContractFindingSide:
    if value in RELEASE_DIFF_CONTRACT_FINDING_SIDE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_CONTRACT_FINDING_SIDE_VALUES!r}")
