from typing import Literal

SecretRotationItemStatus = Literal["due_soon", "ok", "overdue"]

SECRET_ROTATION_ITEM_STATUS_VALUES: set[SecretRotationItemStatus] = {
    "due_soon",
    "ok",
    "overdue",
}


def check_secret_rotation_item_status(value: str) -> SecretRotationItemStatus:
    if value in SECRET_ROTATION_ITEM_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SECRET_ROTATION_ITEM_STATUS_VALUES!r}")
