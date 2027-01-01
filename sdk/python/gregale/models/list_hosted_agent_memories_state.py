from typing import Literal

ListHostedAgentMemoriesState = Literal["active", "pending"]

LIST_HOSTED_AGENT_MEMORIES_STATE_VALUES: set[ListHostedAgentMemoriesState] = {
    "active",
    "pending",
}


def check_list_hosted_agent_memories_state(value: str) -> ListHostedAgentMemoriesState:
    if value in LIST_HOSTED_AGENT_MEMORIES_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_HOSTED_AGENT_MEMORIES_STATE_VALUES!r}")
