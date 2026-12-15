/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A receipt for one scheduled backup. A passing receipt includes confirmed target cleanup.
 */
export type ManagedPostgresBackupVerification = {
  run_id: string;
  database_id: string;
  archive_id: string;
  state: 'queued' | 'restoring' | 'checking' | 'cleaning_up' | 'passed' | 'failed';
  error_code?: string;
  cleanup_code?: string;
  delivered_at: string;
  captured_at?: string;
  checked_at?: string;
  created_at: string;
  finished_at?: string;
};

