from typing import Literal

ObjectLifecycleVersionPreviewStatus = Literal["eligible", "protected", "unverified"]

OBJECT_LIFECYCLE_VERSION_PREVIEW_STATUS_VALUES: set[ObjectLifecycleVersionPreviewStatus] = {
    "eligible",
    "protected",
    "unverified",
}


def check_object_lifecycle_version_preview_status(value: str) -> ObjectLifecycleVersionPreviewStatus:
    if value in OBJECT_LIFECYCLE_VERSION_PREVIEW_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OBJECT_LIFECYCLE_VERSION_PREVIEW_STATUS_VALUES!r}")
