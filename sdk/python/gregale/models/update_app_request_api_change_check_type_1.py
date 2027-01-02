from typing import Literal

UpdateAppRequestApiChangeCheckType1 = Literal["block", "warn"]

UPDATE_APP_REQUEST_API_CHANGE_CHECK_TYPE_1_VALUES: set[UpdateAppRequestApiChangeCheckType1] = {
    "block",
    "warn",
}


def check_update_app_request_api_change_check_type_1(value: str) -> UpdateAppRequestApiChangeCheckType1:
    if value in UPDATE_APP_REQUEST_API_CHANGE_CHECK_TYPE_1_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {UPDATE_APP_REQUEST_API_CHANGE_CHECK_TYPE_1_VALUES!r}"
    )
