from typing import Literal

HostedAgentRunOutcomeCheckState = Literal["cancelled", "failed", "passed", "pending", "skipped", "unavailable"]

HOSTED_AGENT_RUN_OUTCOME_CHECK_STATE_VALUES: set[HostedAgentRunOutcomeCheckState] = {
    "cancelled",
    "failed",
    "passed",
    "pending",
    "skipped",
    "unavailable",
}


def check_hosted_agent_run_outcome_check_state(value: str) -> HostedAgentRunOutcomeCheckState:
    if value in HOSTED_AGENT_RUN_OUTCOME_CHECK_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_OUTCOME_CHECK_STATE_VALUES!r}")
