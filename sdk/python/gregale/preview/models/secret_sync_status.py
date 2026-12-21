from typing import Literal

SecretSyncStatus = Literal["active", "disabled", "failing", "paused_large_removal"]

SECRET_SYNC_STATUS_VALUES: set[SecretSyncStatus] = {
    "active",
    "disabled",
    "failing",
    "paused_large_removal",
}


def check_secret_sync_status(value: str) -> SecretSyncStatus:
    if value in SECRET_SYNC_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SECRET_SYNC_STATUS_VALUES!r}")
