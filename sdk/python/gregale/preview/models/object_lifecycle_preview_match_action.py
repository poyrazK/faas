from typing import Literal

ObjectLifecyclePreviewMatchAction = Literal[
    "create_delete_marker", "create_null_delete_marker", "permanently_delete", "remove_current", "retain_noncurrent"
]

OBJECT_LIFECYCLE_PREVIEW_MATCH_ACTION_VALUES: set[ObjectLifecyclePreviewMatchAction] = {
    "create_delete_marker",
    "create_null_delete_marker",
    "permanently_delete",
    "remove_current",
    "retain_noncurrent",
}


def check_object_lifecycle_preview_match_action(value: str) -> ObjectLifecyclePreviewMatchAction:
    if value in OBJECT_LIFECYCLE_PREVIEW_MATCH_ACTION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OBJECT_LIFECYCLE_PREVIEW_MATCH_ACTION_VALUES!r}")
