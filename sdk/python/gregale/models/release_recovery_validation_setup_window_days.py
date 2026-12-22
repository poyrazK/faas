from typing import Literal

ReleaseRecoveryValidationSetupWindowDays = Literal[1, 3, 7]

RELEASE_RECOVERY_VALIDATION_SETUP_WINDOW_DAYS_VALUES: set[ReleaseRecoveryValidationSetupWindowDays] = {
    1,
    3,
    7,
}


def check_release_recovery_validation_setup_window_days(value: int) -> ReleaseRecoveryValidationSetupWindowDays:
    if value in RELEASE_RECOVERY_VALIDATION_SETUP_WINDOW_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_RECOVERY_VALIDATION_SETUP_WINDOW_DAYS_VALUES!r}"
    )
