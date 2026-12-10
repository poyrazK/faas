from typing import Literal

PreviewWorkloadVerificationStatus = Literal["failed", "pending", "unavailable", "verified"]

PREVIEW_WORKLOAD_VERIFICATION_STATUS_VALUES: set[PreviewWorkloadVerificationStatus] = {
    "failed",
    "pending",
    "unavailable",
    "verified",
}


def check_preview_workload_verification_status(value: str) -> PreviewWorkloadVerificationStatus:
    if value in PREVIEW_WORKLOAD_VERIFICATION_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREVIEW_WORKLOAD_VERIFICATION_STATUS_VALUES!r}")
