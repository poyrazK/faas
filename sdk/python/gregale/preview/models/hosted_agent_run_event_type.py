from typing import Literal

HostedAgentRunEventType = Literal[
    "approval_closed",
    "approval_requested",
    "boot",
    "cancel_requested",
    "loop_detected",
    "model_call",
    "output",
    "setup_finished",
    "setup_started",
    "state",
    "tainted",
    "tool_finished",
    "tool_refused",
    "tool_started",
]

HOSTED_AGENT_RUN_EVENT_TYPE_VALUES: set[HostedAgentRunEventType] = {
    "approval_closed",
    "approval_requested",
    "boot",
    "cancel_requested",
    "loop_detected",
    "model_call",
    "output",
    "setup_finished",
    "setup_started",
    "state",
    "tainted",
    "tool_finished",
    "tool_refused",
    "tool_started",
}


def check_hosted_agent_run_event_type(value: str) -> HostedAgentRunEventType:
    if value in HOSTED_AGENT_RUN_EVENT_TYPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {HOSTED_AGENT_RUN_EVENT_TYPE_VALUES!r}")
