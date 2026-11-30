from typing import Literal

CreateMCPContractOverrideRequestKind = Literal["behavior", "contract", "tool_scan"]

CREATE_MCP_CONTRACT_OVERRIDE_REQUEST_KIND_VALUES: set[CreateMCPContractOverrideRequestKind] = {
    "behavior",
    "contract",
    "tool_scan",
}


def check_create_mcp_contract_override_request_kind(value: str) -> CreateMCPContractOverrideRequestKind:
    if value in CREATE_MCP_CONTRACT_OVERRIDE_REQUEST_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {CREATE_MCP_CONTRACT_OVERRIDE_REQUEST_KIND_VALUES!r}")
