from typing import Literal

HostedAgentRunFanoutPickedBy = Literal["cheapest", "first", "judge", "only", "person"]

HOSTED_AGENT_RUN_FANOUT_PICKED_BY_VALUES: set[HostedAgentRunFanoutPickedBy] = {
    "cheapest",
    "first",
    "judge",
    "only",
    "person",
}


def check_hosted_agent_run_fanout_picked_by(value: str) -> HostedAgentRunFanoutPickedBy:
    if value in HOSTED_AGENT_RUN_FANOUT_PICKED_BY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_FANOUT_PICKED_BY_VALUES!r}")
