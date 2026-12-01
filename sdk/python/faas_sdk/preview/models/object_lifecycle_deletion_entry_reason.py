from typing import Literal

ObjectLifecycleDeletionEntryReason = Literal[
    "configuration",
    "object_protected",
    "preparation_expired",
    "preparation_failed",
    "provider_rejected",
    "provider_uncertain",
]

OBJECT_LIFECYCLE_DELETION_ENTRY_REASON_VALUES: set[ObjectLifecycleDeletionEntryReason] = {
    "configuration",
    "object_protected",
    "preparation_expired",
    "preparation_failed",
    "provider_rejected",
    "provider_uncertain",
}


def check_object_lifecycle_deletion_entry_reason(value: str) -> ObjectLifecycleDeletionEntryReason:
    if value in OBJECT_LIFECYCLE_DELETION_ENTRY_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OBJECT_LIFECYCLE_DELETION_ENTRY_REASON_VALUES!r}")
