from typing import Literal

ReleaseRecoveryProgressStatus = Literal["complete", "expired", "tracking"]

RELEASE_RECOVERY_PROGRESS_STATUS_VALUES: set[ReleaseRecoveryProgressStatus] = {
    "complete",
    "expired",
    "tracking",
}


def check_release_recovery_progress_status(value: str) -> ReleaseRecoveryProgressStatus:
    if value in RELEASE_RECOVERY_PROGRESS_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_RECOVERY_PROGRESS_STATUS_VALUES!r}")
