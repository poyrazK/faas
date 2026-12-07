from typing import Literal

AgentApprovalSettingsRequestApprovalCategoriesItem = Literal[
    "all", "billing", "credentials", "delete", "none", "production", "undo"
]

AGENT_APPROVAL_SETTINGS_REQUEST_APPROVAL_CATEGORIES_ITEM_VALUES: set[
    AgentApprovalSettingsRequestApprovalCategoriesItem
] = {
    "all",
    "billing",
    "credentials",
    "delete",
    "none",
    "production",
    "undo",
}


def check_agent_approval_settings_request_approval_categories_item(
    value: str,
) -> AgentApprovalSettingsRequestApprovalCategoriesItem:
    if value in AGENT_APPROVAL_SETTINGS_REQUEST_APPROVAL_CATEGORIES_ITEM_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {AGENT_APPROVAL_SETTINGS_REQUEST_APPROVAL_CATEGORIES_ITEM_VALUES!r}"
    )
