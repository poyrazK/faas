from typing import Literal

ReleaseRecoveryValidationWindowDays = Literal[1, 3, 7]

RELEASE_RECOVERY_VALIDATION_WINDOW_DAYS_VALUES: set[ReleaseRecoveryValidationWindowDays] = {
    1,
    3,
    7,
}


def check_release_recovery_validation_window_days(value: int) -> ReleaseRecoveryValidationWindowDays:
    if value in RELEASE_RECOVERY_VALIDATION_WINDOW_DAYS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_RECOVERY_VALIDATION_WINDOW_DAYS_VALUES!r}")
