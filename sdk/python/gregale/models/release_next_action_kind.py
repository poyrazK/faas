from typing import Literal

ReleaseNextActionKind = Literal[
    "follow_comparison_repair",
    "open_staging_check",
    "resume_production_verification",
    "review_approval",
    "review_promotion",
    "review_rollback",
    "verify_restored_predecessor",
]

RELEASE_NEXT_ACTION_KIND_VALUES: set[ReleaseNextActionKind] = {
    "follow_comparison_repair",
    "open_staging_check",
    "resume_production_verification",
    "review_approval",
    "review_promotion",
    "review_rollback",
    "verify_restored_predecessor",
}


def check_release_next_action_kind(value: str) -> ReleaseNextActionKind:
    if value in RELEASE_NEXT_ACTION_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_NEXT_ACTION_KIND_VALUES!r}")
