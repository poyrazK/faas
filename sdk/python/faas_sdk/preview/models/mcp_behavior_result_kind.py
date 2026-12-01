from typing import Literal

MCPBehaviorResultKind = Literal["prompt", "resource", "tool"]

MCP_BEHAVIOR_RESULT_KIND_VALUES: set[MCPBehaviorResultKind] = {
    "prompt",
    "resource",
    "tool",
}


def check_mcp_behavior_result_kind(value: str) -> MCPBehaviorResultKind:
    if value in MCP_BEHAVIOR_RESULT_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MCP_BEHAVIOR_RESULT_KIND_VALUES!r}")
