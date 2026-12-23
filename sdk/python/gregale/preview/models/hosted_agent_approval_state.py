from typing import Literal

HostedAgentApprovalState = Literal["approved", "closed", "denied", "expired", "pending"]

HOSTED_AGENT_APPROVAL_STATE_VALUES: set[HostedAgentApprovalState] = {
    "approved",
    "closed",
    "denied",
    "expired",
    "pending",
}


def check_hosted_agent_approval_state(value: str) -> HostedAgentApprovalState:
    if value in HOSTED_AGENT_APPROVAL_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_APPROVAL_STATE_VALUES!r}")
