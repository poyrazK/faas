from typing import Literal

SecretRotationItemKind = Literal["app", "group", "project_environment"]

SECRET_ROTATION_ITEM_KIND_VALUES: set[SecretRotationItemKind] = {
    "app",
    "group",
    "project_environment",
}


def check_secret_rotation_item_kind(value: str) -> SecretRotationItemKind:
    if value in SECRET_ROTATION_ITEM_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SECRET_ROTATION_ITEM_KIND_VALUES!r}")
