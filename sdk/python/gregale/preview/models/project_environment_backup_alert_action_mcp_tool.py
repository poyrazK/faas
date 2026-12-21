from typing import Literal

ProjectEnvironmentBackupAlertActionMcpTool = Literal[
    "gregale_check_environment_postgres_backups", "gregale_plan_environment_postgres_backup_refresh"
]

PROJECT_ENVIRONMENT_BACKUP_ALERT_ACTION_MCP_TOOL_VALUES: set[ProjectEnvironmentBackupAlertActionMcpTool] = {
    "gregale_check_environment_postgres_backups",
    "gregale_plan_environment_postgres_backup_refresh",
}


def check_project_environment_backup_alert_action_mcp_tool(value: str) -> ProjectEnvironmentBackupAlertActionMcpTool:
    if value in PROJECT_ENVIRONMENT_BACKUP_ALERT_ACTION_MCP_TOOL_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_ALERT_ACTION_MCP_TOOL_VALUES!r}"
    )
