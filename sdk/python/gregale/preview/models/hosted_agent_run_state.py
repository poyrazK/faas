from typing import Literal

HostedAgentRunState = Literal[
    "cancelled",
    "delivering",
    "failed",
    "out_of_memory",
    "queued",
    "running",
    "starting",
    "succeeded",
    "timed_out",
    "verifying",
]

HOSTED_AGENT_RUN_STATE_VALUES: set[HostedAgentRunState] = {
    "cancelled",
    "delivering",
    "failed",
    "out_of_memory",
    "queued",
    "running",
    "starting",
    "succeeded",
    "timed_out",
    "verifying",
}


def check_hosted_agent_run_state(value: str) -> HostedAgentRunState:
    if value in HOSTED_AGENT_RUN_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_STATE_VALUES!r}")
