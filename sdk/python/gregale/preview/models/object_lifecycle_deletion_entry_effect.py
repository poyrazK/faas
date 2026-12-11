from typing import Literal

ObjectLifecycleDeletionEntryEffect = Literal[
    "create_delete_marker",
    "expire_current_without_marker",
    "permanent_delete",
    "remove_expired_delete_marker",
    "remove_noncurrent_delete_marker",
    "remove_version_unknown_type",
]

OBJECT_LIFECYCLE_DELETION_ENTRY_EFFECT_VALUES: set[ObjectLifecycleDeletionEntryEffect] = {
    "create_delete_marker",
    "expire_current_without_marker",
    "permanent_delete",
    "remove_expired_delete_marker",
    "remove_noncurrent_delete_marker",
    "remove_version_unknown_type",
}


def check_object_lifecycle_deletion_entry_effect(value: str) -> ObjectLifecycleDeletionEntryEffect:
    if value in OBJECT_LIFECYCLE_DELETION_ENTRY_EFFECT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OBJECT_LIFECYCLE_DELETION_ENTRY_EFFECT_VALUES!r}")
