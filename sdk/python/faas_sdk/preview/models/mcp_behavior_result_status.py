from typing import Literal

MCPBehaviorResultStatus = Literal["failed", "passed"]

MCP_BEHAVIOR_RESULT_STATUS_VALUES: set[MCPBehaviorResultStatus] = {
    "failed",
    "passed",
}


def check_mcp_behavior_result_status(value: str) -> MCPBehaviorResultStatus:
    if value in MCP_BEHAVIOR_RESULT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MCP_BEHAVIOR_RESULT_STATUS_VALUES!r}")
