from typing import Literal

AgentApprovalSettingsResponseSource = Literal["account", "connection", "default"]

AGENT_APPROVAL_SETTINGS_RESPONSE_SOURCE_VALUES: set[AgentApprovalSettingsResponseSource] = {
    "account",
    "connection",
    "default",
}


def check_agent_approval_settings_response_source(value: str) -> AgentApprovalSettingsResponseSource:
    if value in AGENT_APPROVAL_SETTINGS_RESPONSE_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AGENT_APPROVAL_SETTINGS_RESPONSE_SOURCE_VALUES!r}")
