from typing import Literal

CreateOrgAPIKeyRequestRole = Literal["admin", "billing", "developer", "viewer"]

CREATE_ORG_API_KEY_REQUEST_ROLE_VALUES: set[CreateOrgAPIKeyRequestRole] = {
    "admin",
    "billing",
    "developer",
    "viewer",
}


def check_create_org_api_key_request_role(value: str) -> CreateOrgAPIKeyRequestRole:
    if value in CREATE_ORG_API_KEY_REQUEST_ROLE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CREATE_ORG_API_KEY_REQUEST_ROLE_VALUES!r}")
