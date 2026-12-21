from typing import Literal

MCPToolScanBadgeStatus = Literal["clean", "reviewed"]

MCP_TOOL_SCAN_BADGE_STATUS_VALUES: set[MCPToolScanBadgeStatus] = {
    "clean",
    "reviewed",
}


def check_mcp_tool_scan_badge_status(value: str) -> MCPToolScanBadgeStatus:
    if value in MCP_TOOL_SCAN_BADGE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MCP_TOOL_SCAN_BADGE_STATUS_VALUES!r}")
