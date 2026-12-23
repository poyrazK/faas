from typing import Literal

DatabaseRestoreSwitchPreviewStatus = Literal["blocked", "ready", "unknown"]

DATABASE_RESTORE_SWITCH_PREVIEW_STATUS_VALUES: set[DatabaseRestoreSwitchPreviewStatus] = {
    "blocked",
    "ready",
    "unknown",
}


def check_database_restore_switch_preview_status(value: str) -> DatabaseRestoreSwitchPreviewStatus:
    if value in DATABASE_RESTORE_SWITCH_PREVIEW_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DATABASE_RESTORE_SWITCH_PREVIEW_STATUS_VALUES!r}")
