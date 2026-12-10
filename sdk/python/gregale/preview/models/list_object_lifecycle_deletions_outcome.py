from typing import Literal

ListObjectLifecycleDeletionsOutcome = Literal["completed", "deferred", "failed", "pending"]

LIST_OBJECT_LIFECYCLE_DELETIONS_OUTCOME_VALUES: set[ListObjectLifecycleDeletionsOutcome] = {
    "completed",
    "deferred",
    "failed",
    "pending",
}


def check_list_object_lifecycle_deletions_outcome(value: str) -> ListObjectLifecycleDeletionsOutcome:
    if value in LIST_OBJECT_LIFECYCLE_DELETIONS_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_OBJECT_LIFECYCLE_DELETIONS_OUTCOME_VALUES!r}")
