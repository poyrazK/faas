from typing import Literal

ReleaseRecoveryValidationHistoryEntryWindowDays = Literal[1, 3, 7]

RELEASE_RECOVERY_VALIDATION_HISTORY_ENTRY_WINDOW_DAYS_VALUES: set[ReleaseRecoveryValidationHistoryEntryWindowDays] = {
    1,
    3,
    7,
}


def check_release_recovery_validation_history_entry_window_days(
    value: int,
) -> ReleaseRecoveryValidationHistoryEntryWindowDays:
    if value in RELEASE_RECOVERY_VALIDATION_HISTORY_ENTRY_WINDOW_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_RECOVERY_VALIDATION_HISTORY_ENTRY_WINDOW_DAYS_VALUES!r}"
    )
