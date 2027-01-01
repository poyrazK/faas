from typing import Literal

UpdateAppRequestApiChangeCheckType2Type1 = Literal["block", "warn"]

UPDATE_APP_REQUEST_API_CHANGE_CHECK_TYPE_2_TYPE_1_VALUES: set[UpdateAppRequestApiChangeCheckType2Type1] = {
    "block",
    "warn",
}


def check_update_app_request_api_change_check_type_2_type_1(value: str) -> UpdateAppRequestApiChangeCheckType2Type1:
    if value in UPDATE_APP_REQUEST_API_CHANGE_CHECK_TYPE_2_TYPE_1_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {UPDATE_APP_REQUEST_API_CHANGE_CHECK_TYPE_2_TYPE_1_VALUES!r}"
    )
