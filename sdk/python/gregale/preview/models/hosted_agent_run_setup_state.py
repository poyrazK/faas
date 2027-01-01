from typing import Literal

HostedAgentRunSetupState = Literal["deleted", "failed", "preparing", "ready"]

HOSTED_AGENT_RUN_SETUP_STATE_VALUES: set[HostedAgentRunSetupState] = {
    "deleted",
    "failed",
    "preparing",
    "ready",
}


def check_hosted_agent_run_setup_state(value: str) -> HostedAgentRunSetupState:
    if value in HOSTED_AGENT_RUN_SETUP_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_SETUP_STATE_VALUES!r}")
