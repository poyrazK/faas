from typing import Literal

AppManifestApiChangeCheck = Literal["block", "warn"]

APP_MANIFEST_API_CHANGE_CHECK_VALUES: set[AppManifestApiChangeCheck] = {
    "block",
    "warn",
}


def check_app_manifest_api_change_check(value: str) -> AppManifestApiChangeCheck:
    if value in APP_MANIFEST_API_CHANGE_CHECK_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {APP_MANIFEST_API_CHANGE_CHECK_VALUES!r}")
