from typing import Literal

ObjectLifecycleDeleteMarkerPreviewReason = Literal[
    "deletion_unavailable", "history_unavailable", "protection_unavailable"
]

OBJECT_LIFECYCLE_DELETE_MARKER_PREVIEW_REASON_VALUES: set[ObjectLifecycleDeleteMarkerPreviewReason] = {
    "deletion_unavailable",
    "history_unavailable",
    "protection_unavailable",
}


def check_object_lifecycle_delete_marker_preview_reason(value: str) -> ObjectLifecycleDeleteMarkerPreviewReason:
    if value in OBJECT_LIFECYCLE_DELETE_MARKER_PREVIEW_REASON_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {OBJECT_LIFECYCLE_DELETE_MARKER_PREVIEW_REASON_VALUES!r}"
    )
