from typing import Literal

HostedAgentRunOutcomeCheckStatus = Literal["cancelled", "failed", "passed", "pending", "skipped", "unavailable"]

HOSTED_AGENT_RUN_OUTCOME_CHECK_STATUS_VALUES: set[HostedAgentRunOutcomeCheckStatus] = {
    "cancelled",
    "failed",
    "passed",
    "pending",
    "skipped",
    "unavailable",
}


def check_hosted_agent_run_outcome_check_status(value: str) -> HostedAgentRunOutcomeCheckStatus:
    if value in HOSTED_AGENT_RUN_OUTCOME_CHECK_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_OUTCOME_CHECK_STATUS_VALUES!r}")
