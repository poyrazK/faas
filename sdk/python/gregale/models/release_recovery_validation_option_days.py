from typing import Literal

ReleaseRecoveryValidationOptionDays = Literal[1, 3, 7]

RELEASE_RECOVERY_VALIDATION_OPTION_DAYS_VALUES: set[ReleaseRecoveryValidationOptionDays] = {
    1,
    3,
    7,
}


def check_release_recovery_validation_option_days(value: int) -> ReleaseRecoveryValidationOptionDays:
    if value in RELEASE_RECOVERY_VALIDATION_OPTION_DAYS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_RECOVERY_VALIDATION_OPTION_DAYS_VALUES!r}")
