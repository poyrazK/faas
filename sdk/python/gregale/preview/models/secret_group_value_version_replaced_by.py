from typing import Literal

SecretGroupValueVersionReplacedBy = Literal["delete", "set"]

SECRET_GROUP_VALUE_VERSION_REPLACED_BY_VALUES: set[SecretGroupValueVersionReplacedBy] = {
    "delete",
    "set",
}


def check_secret_group_value_version_replaced_by(value: str) -> SecretGroupValueVersionReplacedBy:
    if value in SECRET_GROUP_VALUE_VERSION_REPLACED_BY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SECRET_GROUP_VALUE_VERSION_REPLACED_BY_VALUES!r}")
