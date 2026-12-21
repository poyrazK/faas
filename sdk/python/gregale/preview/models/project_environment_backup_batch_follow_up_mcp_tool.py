from typing import Literal

ProjectEnvironmentBackupBatchFollowUpMcpTool = Literal["gregale_plan_environment_postgres_backup_refresh"]

PROJECT_ENVIRONMENT_BACKUP_BATCH_FOLLOW_UP_MCP_TOOL_VALUES: set[ProjectEnvironmentBackupBatchFollowUpMcpTool] = {
    "gregale_plan_environment_postgres_backup_refresh",
}


def check_project_environment_backup_batch_follow_up_mcp_tool(
    value: str,
) -> ProjectEnvironmentBackupBatchFollowUpMcpTool:
    if value in PROJECT_ENVIRONMENT_BACKUP_BATCH_FOLLOW_UP_MCP_TOOL_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_BATCH_FOLLOW_UP_MCP_TOOL_VALUES!r}"
    )
