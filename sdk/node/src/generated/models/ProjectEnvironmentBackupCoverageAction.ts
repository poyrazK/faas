/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentBackupBatchPlanArgs } from './ProjectEnvironmentBackupBatchPlanArgs.js';
/**
 * A read-only command or tool for examining an environment's backup coverage.
 */
export type ProjectEnvironmentBackupCoverageAction = {
  code: 'check_environment_backups' | 'inspect_environment_backup_policy';
  command_args: Array<string>;
  mcp_tool?: 'gregale_check_environment_postgres_backups';
  mcp_args?: ProjectEnvironmentBackupBatchPlanArgs;
};

