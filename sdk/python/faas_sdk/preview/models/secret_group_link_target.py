from typing import Literal

SecretGroupLinkTarget = Literal["app", "environment"]

SECRET_GROUP_LINK_TARGET_VALUES: set[SecretGroupLinkTarget] = {
    "app",
    "environment",
}


def check_secret_group_link_target(value: str) -> SecretGroupLinkTarget:
    if value in SECRET_GROUP_LINK_TARGET_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SECRET_GROUP_LINK_TARGET_VALUES!r}")
