from typing import Literal

DatabaseRestoreSwitchRehearsalCleanup = Literal["complete", "pending"]

DATABASE_RESTORE_SWITCH_REHEARSAL_CLEANUP_VALUES: set[DatabaseRestoreSwitchRehearsalCleanup] = {
    "complete",
    "pending",
}


def check_database_restore_switch_rehearsal_cleanup(value: str) -> DatabaseRestoreSwitchRehearsalCleanup:
    if value in DATABASE_RESTORE_SWITCH_REHEARSAL_CLEANUP_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DATABASE_RESTORE_SWITCH_REHEARSAL_CLEANUP_VALUES!r}")
