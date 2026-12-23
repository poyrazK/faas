from typing import Literal

WorkflowAgentSessionState = Literal["closed", "exhausted", "expired", "incomplete", "ready", "running"]

WORKFLOW_AGENT_SESSION_STATE_VALUES: set[WorkflowAgentSessionState] = {
    "closed",
    "exhausted",
    "expired",
    "incomplete",
    "ready",
    "running",
}


def check_workflow_agent_session_state(value: str) -> WorkflowAgentSessionState:
    if value in WORKFLOW_AGENT_SESSION_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {WORKFLOW_AGENT_SESSION_STATE_VALUES!r}")
