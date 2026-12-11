from typing import Literal

DataAPIMCPAgentsModeRequestMode = Literal["all", "only-listed"]

DATA_APIMCP_AGENTS_MODE_REQUEST_MODE_VALUES: set[DataAPIMCPAgentsModeRequestMode] = {
    "all",
    "only-listed",
}


def check_data_apimcp_agents_mode_request_mode(value: str) -> DataAPIMCPAgentsModeRequestMode:
    if value in DATA_APIMCP_AGENTS_MODE_REQUEST_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DATA_APIMCP_AGENTS_MODE_REQUEST_MODE_VALUES!r}")
