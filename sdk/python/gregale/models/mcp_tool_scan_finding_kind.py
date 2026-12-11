from typing import Literal

MCPToolScanFindingKind = Literal["prompt", "resource", "resource_template", "tool"]

MCP_TOOL_SCAN_FINDING_KIND_VALUES: set[MCPToolScanFindingKind] = {
    "prompt",
    "resource",
    "resource_template",
    "tool",
}


def check_mcp_tool_scan_finding_kind(value: str) -> MCPToolScanFindingKind:
    if value in MCP_TOOL_SCAN_FINDING_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MCP_TOOL_SCAN_FINDING_KIND_VALUES!r}")
