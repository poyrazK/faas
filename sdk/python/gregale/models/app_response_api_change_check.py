from typing import Literal

AppResponseApiChangeCheck = Literal["block", "warn"]

APP_RESPONSE_API_CHANGE_CHECK_VALUES: set[AppResponseApiChangeCheck] = {
    "block",
    "warn",
}


def check_app_response_api_change_check(value: str) -> AppResponseApiChangeCheck:
    if value in APP_RESPONSE_API_CHANGE_CHECK_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {APP_RESPONSE_API_CHANGE_CHECK_VALUES!r}")
