from typing import Literal

ProjectEnvironmentBackupCoverageActionMcpTool = Literal["gregale_check_environment_postgres_backups"]

PROJECT_ENVIRONMENT_BACKUP_COVERAGE_ACTION_MCP_TOOL_VALUES: set[ProjectEnvironmentBackupCoverageActionMcpTool] = {
    "gregale_check_environment_postgres_backups",
}


def check_project_environment_backup_coverage_action_mcp_tool(
    value: str,
) -> ProjectEnvironmentBackupCoverageActionMcpTool:
    if value in PROJECT_ENVIRONMENT_BACKUP_COVERAGE_ACTION_MCP_TOOL_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_ENVIRONMENT_BACKUP_COVERAGE_ACTION_MCP_TOOL_VALUES!r}"
    )
