from typing import Literal

DatabaseRestoreSwitchRehearsalStatus = Literal["blocked", "matched"]

DATABASE_RESTORE_SWITCH_REHEARSAL_STATUS_VALUES: set[DatabaseRestoreSwitchRehearsalStatus] = {
    "blocked",
    "matched",
}


def check_database_restore_switch_rehearsal_status(value: str) -> DatabaseRestoreSwitchRehearsalStatus:
    if value in DATABASE_RESTORE_SWITCH_REHEARSAL_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DATABASE_RESTORE_SWITCH_REHEARSAL_STATUS_VALUES!r}")
