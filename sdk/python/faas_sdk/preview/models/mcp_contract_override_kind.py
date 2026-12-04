from typing import Literal

MCPContractOverrideKind = Literal["behavior", "contract", "tool_scan"]

MCP_CONTRACT_OVERRIDE_KIND_VALUES: set[MCPContractOverrideKind] = {
    "behavior",
    "contract",
    "tool_scan",
}


def check_mcp_contract_override_kind(value: str) -> MCPContractOverrideKind:
    if value in MCP_CONTRACT_OVERRIDE_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MCP_CONTRACT_OVERRIDE_KIND_VALUES!r}")
