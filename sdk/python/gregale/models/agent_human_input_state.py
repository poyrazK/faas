from typing import Literal

AgentHumanInputState = Literal["answered", "cancelled", "expired", "pending"]

AGENT_HUMAN_INPUT_STATE_VALUES: set[AgentHumanInputState] = {
    "answered",
    "cancelled",
    "expired",
    "pending",
}


def check_agent_human_input_state(value: str) -> AgentHumanInputState:
    if value in AGENT_HUMAN_INPUT_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AGENT_HUMAN_INPUT_STATE_VALUES!r}")
