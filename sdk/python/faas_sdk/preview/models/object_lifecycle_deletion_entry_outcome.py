from typing import Literal

ObjectLifecycleDeletionEntryOutcome = Literal["completed", "deferred", "failed", "pending"]

OBJECT_LIFECYCLE_DELETION_ENTRY_OUTCOME_VALUES: set[ObjectLifecycleDeletionEntryOutcome] = {
    "completed",
    "deferred",
    "failed",
    "pending",
}


def check_object_lifecycle_deletion_entry_outcome(value: str) -> ObjectLifecycleDeletionEntryOutcome:
    if value in OBJECT_LIFECYCLE_DELETION_ENTRY_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OBJECT_LIFECYCLE_DELETION_ENTRY_OUTCOME_VALUES!r}")
