from typing import Literal

SecretSyncTargetKind = Literal["app"]

SECRET_SYNC_TARGET_KIND_VALUES: set[SecretSyncTargetKind] = {
    "app",
}


def check_secret_sync_target_kind(value: str) -> SecretSyncTargetKind:
    if value in SECRET_SYNC_TARGET_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SECRET_SYNC_TARGET_KIND_VALUES!r}")
