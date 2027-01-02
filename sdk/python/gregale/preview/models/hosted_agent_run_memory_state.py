from typing import Literal

HostedAgentRunMemoryState = Literal["active", "pending"]

HOSTED_AGENT_RUN_MEMORY_STATE_VALUES: set[HostedAgentRunMemoryState] = {
    "active",
    "pending",
}


def check_hosted_agent_run_memory_state(value: str) -> HostedAgentRunMemoryState:
    if value in HOSTED_AGENT_RUN_MEMORY_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_MEMORY_STATE_VALUES!r}")
