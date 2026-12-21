from typing import Literal

SecretSyncTargetKind = Literal["app", "project_environment", "secret_group"]

SECRET_SYNC_TARGET_KIND_VALUES: set[SecretSyncTargetKind] = {
    "app",
    "project_environment",
    "secret_group",
}


def check_secret_sync_target_kind(value: str) -> SecretSyncTargetKind:
    if value in SECRET_SYNC_TARGET_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SECRET_SYNC_TARGET_KIND_VALUES!r}")
