from typing import Literal

MCPToolScanBadgeSource = Literal["deployment", "listing"]

MCP_TOOL_SCAN_BADGE_SOURCE_VALUES: set[MCPToolScanBadgeSource] = {
    "deployment",
    "listing",
}


def check_mcp_tool_scan_badge_source(value: str) -> MCPToolScanBadgeSource:
    if value in MCP_TOOL_SCAN_BADGE_SOURCE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MCP_TOOL_SCAN_BADGE_SOURCE_VALUES!r}")
