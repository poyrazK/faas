from typing import Literal

SetReleaseRecoveryFixRequestValidationWindowDays = Literal[1, 3, 7]

SET_RELEASE_RECOVERY_FIX_REQUEST_VALIDATION_WINDOW_DAYS_VALUES: set[
    SetReleaseRecoveryFixRequestValidationWindowDays
] = {
    1,
    3,
    7,
}


def check_set_release_recovery_fix_request_validation_window_days(
    value: int,
) -> SetReleaseRecoveryFixRequestValidationWindowDays:
    if value in SET_RELEASE_RECOVERY_FIX_REQUEST_VALIDATION_WINDOW_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {SET_RELEASE_RECOVERY_FIX_REQUEST_VALIDATION_WINDOW_DAYS_VALUES!r}"
    )
