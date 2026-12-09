/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The environment's latest refresh status for a dependent PostgreSQL database.
 */
export type ProjectEnvironmentBackupRefreshStatus = {
  operation_id: string;
  state: 'exporting' | 'delivering' | 'awaiting_verification' | 'verifying' | 'cleaning_up' | 'passed' | 'failed';
  archive_id?: string;
  error_code?: string;
};

