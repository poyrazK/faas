from typing import Literal

ObjectLifecycleDeletionEntryRuleKind = Literal["current", "expired_marker", "noncurrent"]

OBJECT_LIFECYCLE_DELETION_ENTRY_RULE_KIND_VALUES: set[ObjectLifecycleDeletionEntryRuleKind] = {
    "current",
    "expired_marker",
    "noncurrent",
}


def check_object_lifecycle_deletion_entry_rule_kind(value: str) -> ObjectLifecycleDeletionEntryRuleKind:
    if value in OBJECT_LIFECYCLE_DELETION_ENTRY_RULE_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {OBJECT_LIFECYCLE_DELETION_ENTRY_RULE_KIND_VALUES!r}")
