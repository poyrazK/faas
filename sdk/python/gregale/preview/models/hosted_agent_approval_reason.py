from typing import Literal

HostedAgentApprovalReason = Literal["policy", "taint"]

HOSTED_AGENT_APPROVAL_REASON_VALUES: set[HostedAgentApprovalReason] = {
    "policy",
    "taint",
}


def check_hosted_agent_approval_reason(value: str) -> HostedAgentApprovalReason:
    if value in HOSTED_AGENT_APPROVAL_REASON_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_APPROVAL_REASON_VALUES!r}")
