from typing import Literal

WorkflowAgentSessionSummaryState = Literal["closed", "exhausted", "expired", "incomplete", "ready", "running"]

WORKFLOW_AGENT_SESSION_SUMMARY_STATE_VALUES: set[WorkflowAgentSessionSummaryState] = {
    "closed",
    "exhausted",
    "expired",
    "incomplete",
    "ready",
    "running",
}


def check_workflow_agent_session_summary_state(value: str) -> WorkflowAgentSessionSummaryState:
    if value in WORKFLOW_AGENT_SESSION_SUMMARY_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {WORKFLOW_AGENT_SESSION_SUMMARY_STATE_VALUES!r}")
