/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A follow-up command or tool grounded in the reviewed backup results.
 */
export type ProjectEnvironmentBackupFollowUp = {
  code: 'plan_backup_refresh' | 'follow_backup_refresh' | 'inspect_backup_destination' | 'check_environment_backups';
  command_args: Array<string>;
  mcp_tool?: string;
  mcp_args?: Record<string, string>;
};

