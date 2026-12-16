from typing import Literal

ObjectLifecycleVersionPreviewReason = Literal[
    "deletion_unavailable",
    "event_hold",
    "history_unavailable",
    "legal_hold",
    "metadata_unavailable",
    "protection_unavailable",
    "retention",
]

OBJECT_LIFECYCLE_VERSION_PREVIEW_REASON_VALUES: set[ObjectLifecycleVersionPreviewReason] = {
    "deletion_unavailable",
    "event_hold",
    "history_unavailable",
    "legal_hold",
    "metadata_unavailable",
    "protection_unavailable",
    "retention",
}


def check_object_lifecycle_version_preview_reason(value: str) -> ObjectLifecycleVersionPreviewReason:
    if value in OBJECT_LIFECYCLE_VERSION_PREVIEW_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OBJECT_LIFECYCLE_VERSION_PREVIEW_REASON_VALUES!r}")
