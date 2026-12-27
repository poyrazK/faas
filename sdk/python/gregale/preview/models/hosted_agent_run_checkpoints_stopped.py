from typing import Literal

HostedAgentRunCheckpointsStopped = Literal["failed", "max_steps", "timeout", "too_large"]

HOSTED_AGENT_RUN_CHECKPOINTS_STOPPED_VALUES: set[HostedAgentRunCheckpointsStopped] = {
    "failed",
    "max_steps",
    "timeout",
    "too_large",
}


def check_hosted_agent_run_checkpoints_stopped(value: str) -> HostedAgentRunCheckpointsStopped:
    if value in HOSTED_AGENT_RUN_CHECKPOINTS_STOPPED_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_CHECKPOINTS_STOPPED_VALUES!r}")
