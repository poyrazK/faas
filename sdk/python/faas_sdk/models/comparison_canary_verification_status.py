from typing import Literal

ComparisonCanaryVerificationStatus = Literal["failed", "pending", "verified"]

COMPARISON_CANARY_VERIFICATION_STATUS_VALUES: set[ComparisonCanaryVerificationStatus] = {
    "failed",
    "pending",
    "verified",
}


def check_comparison_canary_verification_status(
    value: str,
) -> ComparisonCanaryVerificationStatus:
    if value in COMPARISON_CANARY_VERIFICATION_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {COMPARISON_CANARY_VERIFICATION_STATUS_VALUES!r}")
