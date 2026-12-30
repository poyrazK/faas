from typing import Literal

ListHostedAgentRunsState = Literal[
    "awaiting_approval",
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

LIST_HOSTED_AGENT_RUNS_STATE_VALUES: set[ListHostedAgentRunsState] = {
    "awaiting_approval",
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


def check_list_hosted_agent_runs_state(value: str) -> ListHostedAgentRunsState:
    if value in LIST_HOSTED_AGENT_RUNS_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_HOSTED_AGENT_RUNS_STATE_VALUES!r}")
