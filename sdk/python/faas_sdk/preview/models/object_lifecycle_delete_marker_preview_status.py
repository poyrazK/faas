from typing import Literal

ObjectLifecycleDeleteMarkerPreviewStatus = Literal["eligible", "older_versions_remain", "unverified"]

OBJECT_LIFECYCLE_DELETE_MARKER_PREVIEW_STATUS_VALUES: set[ObjectLifecycleDeleteMarkerPreviewStatus] = {
    "eligible",
    "older_versions_remain",
    "unverified",
}


def check_object_lifecycle_delete_marker_preview_status(value: str) -> ObjectLifecycleDeleteMarkerPreviewStatus:
    if value in OBJECT_LIFECYCLE_DELETE_MARKER_PREVIEW_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {OBJECT_LIFECYCLE_DELETE_MARKER_PREVIEW_STATUS_VALUES!r}"
    )
