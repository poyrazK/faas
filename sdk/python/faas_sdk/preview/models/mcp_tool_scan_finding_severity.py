from typing import Literal

MCPToolScanFindingSeverity = Literal["high", "low", "medium"]

MCP_TOOL_SCAN_FINDING_SEVERITY_VALUES: set[MCPToolScanFindingSeverity] = {
    "high",
    "low",
    "medium",
}


def check_mcp_tool_scan_finding_severity(value: str) -> MCPToolScanFindingSeverity:
    if value in MCP_TOOL_SCAN_FINDING_SEVERITY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MCP_TOOL_SCAN_FINDING_SEVERITY_VALUES!r}")
