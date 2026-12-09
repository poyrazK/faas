/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresBackupVerification } from './ManagedPostgresBackupVerification.js';
/**
 * Delivery and verification progress for one on-demand portable backup.
 */
export type ManagedPostgresBackupRefresh = {
  operation_id: string;
  database_id: string;
  /**
   * Digest of the plan admitted for this operation.
   */
  plan_digest?: string;
  state: 'exporting' | 'delivering' | 'awaiting_verification' | 'verifying' | 'cleaning_up' | 'passed' | 'failed';
  created_at: string;
  delivered_at?: string;
  finished_at?: string;
  /**
   * Exact archive published by this operation.
   */
  archive_id?: string;
  error_code?: string;
  verification?: ManagedPostgresBackupVerification;
};

