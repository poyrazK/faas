from typing import Literal

HostedAgentRunWorkspaceStatus = Literal["expired", "kept", "not_kept"]

HOSTED_AGENT_RUN_WORKSPACE_STATUS_VALUES: set[HostedAgentRunWorkspaceStatus] = {
    "expired",
    "kept",
    "not_kept",
}


def check_hosted_agent_run_workspace_status(value: str) -> HostedAgentRunWorkspaceStatus:
    if value in HOSTED_AGENT_RUN_WORKSPACE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_WORKSPACE_STATUS_VALUES!r}")
