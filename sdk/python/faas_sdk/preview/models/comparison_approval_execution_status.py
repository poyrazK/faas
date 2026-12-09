from typing import Literal

ComparisonApprovalExecutionStatus = Literal["applied", "applying", "blocked", "expired", "queued", "stale"]

COMPARISON_APPROVAL_EXECUTION_STATUS_VALUES: set[ComparisonApprovalExecutionStatus] = {
    "applied",
    "applying",
    "blocked",
    "expired",
    "queued",
    "stale",
}


def check_comparison_approval_execution_status(value: str) -> ComparisonApprovalExecutionStatus:
    if value in COMPARISON_APPROVAL_EXECUTION_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {COMPARISON_APPROVAL_EXECUTION_STATUS_VALUES!r}")
