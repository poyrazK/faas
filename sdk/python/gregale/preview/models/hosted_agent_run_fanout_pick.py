from typing import Literal

HostedAgentRunFanoutPick = Literal["cheapest", "first", "judge"]

HOSTED_AGENT_RUN_FANOUT_PICK_VALUES: set[HostedAgentRunFanoutPick] = {
    "cheapest",
    "first",
    "judge",
}


def check_hosted_agent_run_fanout_pick(value: str) -> HostedAgentRunFanoutPick:
    if value in HOSTED_AGENT_RUN_FANOUT_PICK_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_FANOUT_PICK_VALUES!r}")
