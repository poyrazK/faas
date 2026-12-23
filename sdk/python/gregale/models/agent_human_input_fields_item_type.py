from typing import Literal

AgentHumanInputFieldsItemType = Literal["choice", "text"]

AGENT_HUMAN_INPUT_FIELDS_ITEM_TYPE_VALUES: set[AgentHumanInputFieldsItemType] = {
    "choice",
    "text",
}


def check_agent_human_input_fields_item_type(value: str) -> AgentHumanInputFieldsItemType:
    if value in AGENT_HUMAN_INPUT_FIELDS_ITEM_TYPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AGENT_HUMAN_INPUT_FIELDS_ITEM_TYPE_VALUES!r}")
