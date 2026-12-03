from typing import Literal

APIKeyResponseRole = Literal["admin", "billing", "developer", "viewer"]

API_KEY_RESPONSE_ROLE_VALUES: set[APIKeyResponseRole] = {
    "admin",
    "billing",
    "developer",
    "viewer",
}


def check_api_key_response_role(value: str) -> APIKeyResponseRole:
    if value in API_KEY_RESPONSE_ROLE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {API_KEY_RESPONSE_ROLE_VALUES!r}")
