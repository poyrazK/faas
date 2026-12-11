from typing import Literal

AppResponseManagedKind = Literal["auth"]

APP_RESPONSE_MANAGED_KIND_VALUES: set[AppResponseManagedKind] = {
    "auth",
}


def check_app_response_managed_kind(value: str) -> AppResponseManagedKind:
    if value in APP_RESPONSE_MANAGED_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {APP_RESPONSE_MANAGED_KIND_VALUES!r}")
