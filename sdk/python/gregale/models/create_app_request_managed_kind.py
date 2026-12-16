from typing import Literal

CreateAppRequestManagedKind = Literal["auth"]

CREATE_APP_REQUEST_MANAGED_KIND_VALUES: set[CreateAppRequestManagedKind] = {
    "auth",
}


def check_create_app_request_managed_kind(value: str) -> CreateAppRequestManagedKind:
    if value in CREATE_APP_REQUEST_MANAGED_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CREATE_APP_REQUEST_MANAGED_KIND_VALUES!r}")
