from typing import Literal

AgentApprovalResponseComparisonExecutionStatus = Literal["applied", "applying", "blocked", "expired", "queued", "stale"]

AGENT_APPROVAL_RESPONSE_COMPARISON_EXECUTION_STATUS_VALUES: set[AgentApprovalResponseComparisonExecutionStatus] = {
    "applied",
    "applying",
    "blocked",
    "expired",
    "queued",
    "stale",
}


def check_agent_approval_response_comparison_execution_status(
    value: str,
) -> AgentApprovalResponseComparisonExecutionStatus:
    if value in AGENT_APPROVAL_RESPONSE_COMPARISON_EXECUTION_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {AGENT_APPROVAL_RESPONSE_COMPARISON_EXECUTION_STATUS_VALUES!r}"
    )
