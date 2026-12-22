from typing import Literal

SecretSyncProvider = Literal["1password", "doppler"]

SECRET_SYNC_PROVIDER_VALUES: set[SecretSyncProvider] = {
    "1password",
    "doppler",
}


def check_secret_sync_provider(value: str) -> SecretSyncProvider:
    if value in SECRET_SYNC_PROVIDER_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SECRET_SYNC_PROVIDER_VALUES!r}")
