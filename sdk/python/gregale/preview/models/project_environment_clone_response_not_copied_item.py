from typing import Literal

ProjectEnvironmentCloneResponseNotCopiedItem = Literal[
    "alert_rules", "consumers", "crons", "event_subscriptions", "stored_workflows"
]

PROJECT_ENVIRONMENT_CLONE_RESPONSE_NOT_COPIED_ITEM_VALUES: set[ProjectEnvironmentCloneResponseNotCopiedItem] = {
    "alert_rules",
    "consumers",
    "crons",
    "event_subscriptions",
    "stored_workflows",
}


def check_project_environment_clone_response_not_copied_item(
    value: str,
) -> ProjectEnvironmentCloneResponseNotCopiedItem:
    if value in PROJECT_ENVIRONMENT_CLONE_RESPONSE_NOT_COPIED_ITEM_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_CLONE_RESPONSE_NOT_COPIED_ITEM_VALUES!r}"
    )
