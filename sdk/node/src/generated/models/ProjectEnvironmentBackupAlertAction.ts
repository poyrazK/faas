/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupBatchPlanArgs } from './ProjectEnvironmentBackupBatchPlanArgs.js';
/**
 * A command or MCP call for investigating an environment backup alert.
 */
export type ProjectEnvironmentBackupAlertAction = {
  code: 'check_environment_backups' | 'plan_at_risk_backup_refresh_batch';
  command_args: Array<string>;
  mcp_tool: 'gregale_check_environment_postgres_backups' | 'gregale_plan_environment_postgres_backup_refresh';
  mcp_args: ProjectEnvironmentBackupBatchPlanArgs;
};

