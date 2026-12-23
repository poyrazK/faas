from typing import Literal

SecretSyncLastErrorCode = Literal[
    "provider_auth_failed",
    "provider_not_found",
    "provider_rate_limited",
    "provider_unavailable",
    "source_invalid",
    "target_limit",
]

SECRET_SYNC_LAST_ERROR_CODE_VALUES: set[SecretSyncLastErrorCode] = {
    "provider_auth_failed",
    "provider_not_found",
    "provider_rate_limited",
    "provider_unavailable",
    "source_invalid",
    "target_limit",
}


def check_secret_sync_last_error_code(value: str) -> SecretSyncLastErrorCode:
    if value in SECRET_SYNC_LAST_ERROR_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SECRET_SYNC_LAST_ERROR_CODE_VALUES!r}")
