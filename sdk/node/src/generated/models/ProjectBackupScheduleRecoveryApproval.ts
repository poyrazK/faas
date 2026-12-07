/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { StartManagedPostgresBackupRefreshRequest } from './StartManagedPostgresBackupRefreshRequest.js';
export type ProjectBackupScheduleRecoveryApproval = {
  /**
   * Keep this identifier when retrying the approved refresh.
   */
  operation_id: string;
  /**
   * POST path for the exact refresh operation.
   */
  api_path: string;
  request: StartManagedPostgresBackupRefreshRequest;
  command_args: Array<string>;
};

