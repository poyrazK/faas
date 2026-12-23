from typing import Literal

ReleaseRecoveryValidationScheduleStatus = Literal["ready", "scheduled", "unavailable"]

RELEASE_RECOVERY_VALIDATION_SCHEDULE_STATUS_VALUES: set[ReleaseRecoveryValidationScheduleStatus] = {
    "ready",
    "scheduled",
    "unavailable",
}


def check_release_recovery_validation_schedule_status(value: str) -> ReleaseRecoveryValidationScheduleStatus:
    if value in RELEASE_RECOVERY_VALIDATION_SCHEDULE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_RECOVERY_VALIDATION_SCHEDULE_STATUS_VALUES!r}"
    )
