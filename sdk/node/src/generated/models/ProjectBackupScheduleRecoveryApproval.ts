/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { StartManagedPostgresBackupRefreshRequest } from './StartManagedPostgresBackupRefreshRequest.js';
/**
 * The expected schedule and refresh identity required to apply a recovery preview.
 */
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

