from typing import Literal

DataAPIMCPAgentsResponseMode = Literal["all", "only-listed"]

DATA_APIMCP_AGENTS_RESPONSE_MODE_VALUES: set[DataAPIMCPAgentsResponseMode] = {
    "all",
    "only-listed",
}


def check_data_apimcp_agents_response_mode(value: str) -> DataAPIMCPAgentsResponseMode:
    if value in DATA_APIMCP_AGENTS_RESPONSE_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DATA_APIMCP_AGENTS_RESPONSE_MODE_VALUES!r}")
