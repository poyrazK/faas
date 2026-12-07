/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupBatchPlanArgs } from './ProjectEnvironmentBackupBatchPlanArgs.js';
/**
 * A scoped action to recheck backup freshness after the batch finishes.
 */
export type ProjectEnvironmentBackupBatchFollowUp = {
  code: 'plan_backup_refresh_batch' | 'plan_at_risk_backup_refresh_batch';
  eligible_database_count: number;
  command_args: Array<string>;
  mcp_tool: 'gregale_plan_environment_postgres_backup_refresh';
  mcp_args: ProjectEnvironmentBackupBatchPlanArgs;
};

