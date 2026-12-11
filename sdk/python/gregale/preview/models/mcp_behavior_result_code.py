from typing import Literal

MCPBehaviorResultCode = Literal[
    "not_run", "operation_failed", "result_mismatch", "timeout", "tool_error", "tool_not_found", "tool_not_read_only"
]

MCP_BEHAVIOR_RESULT_CODE_VALUES: set[MCPBehaviorResultCode] = {
    "not_run",
    "operation_failed",
    "result_mismatch",
    "timeout",
    "tool_error",
    "tool_not_found",
    "tool_not_read_only",
}


def check_mcp_behavior_result_code(value: str) -> MCPBehaviorResultCode:
    if value in MCP_BEHAVIOR_RESULT_CODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MCP_BEHAVIOR_RESULT_CODE_VALUES!r}")
