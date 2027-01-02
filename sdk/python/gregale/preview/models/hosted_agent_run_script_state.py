from typing import Literal

HostedAgentRunScriptState = Literal["completed", "interrupted", "running", "stopped"]

HOSTED_AGENT_RUN_SCRIPT_STATE_VALUES: set[HostedAgentRunScriptState] = {
    "completed",
    "interrupted",
    "running",
    "stopped",
}


def check_hosted_agent_run_script_state(value: str) -> HostedAgentRunScriptState:
    if value in HOSTED_AGENT_RUN_SCRIPT_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_SCRIPT_STATE_VALUES!r}")
