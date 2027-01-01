from typing import Literal

APIChangesPolicy = Literal["block", "warn"]

API_CHANGES_POLICY_VALUES: set[APIChangesPolicy] = {
    "block",
    "warn",
}


def check_api_changes_policy(value: str) -> APIChangesPolicy:
    if value in API_CHANGES_POLICY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {API_CHANGES_POLICY_VALUES!r}")
