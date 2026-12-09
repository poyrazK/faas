/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Exact read-only inspection for a pending reviewed backup.
 */
export type BackupSchedulePendingFollowUp = {
  code: 'recheck_first_run' | 'inspect_backup_schedule' | 'inspect_backup_verification';
  api_path: string;
  command_args: Array<string>;
};

