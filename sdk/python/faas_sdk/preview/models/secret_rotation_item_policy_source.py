from typing import Literal

SecretRotationItemPolicySource = Literal["default", "key"]

SECRET_ROTATION_ITEM_POLICY_SOURCE_VALUES: set[SecretRotationItemPolicySource] = {
    "default",
    "key",
}


def check_secret_rotation_item_policy_source(value: str) -> SecretRotationItemPolicySource:
    if value in SECRET_ROTATION_ITEM_POLICY_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SECRET_ROTATION_ITEM_POLICY_SOURCE_VALUES!r}")
