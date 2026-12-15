from typing import Literal

ReleaseEventRecoveryJobState = Literal[
    "cancelled", "completed", "completed_with_failures", "expired", "failed", "running"
]

RELEASE_EVENT_RECOVERY_JOB_STATE_VALUES: set[ReleaseEventRecoveryJobState] = {
    "cancelled",
    "completed",
    "completed_with_failures",
    "expired",
    "failed",
    "running",
}


def check_release_event_recovery_job_state(value: str) -> ReleaseEventRecoveryJobState:
    if value in RELEASE_EVENT_RECOVERY_JOB_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_RECOVERY_JOB_STATE_VALUES!r}")
