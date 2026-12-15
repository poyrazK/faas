/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresBackupCheck } from './ManagedPostgresBackupCheck.js';
import type { ManagedPostgresRecoveryAction } from './ManagedPostgresRecoveryAction.js';
import type { ProjectPromotionRecoveryBinding } from './ProjectPromotionRecoveryBinding.js';
/**
 * The recovery evidence available for a database used by the promotion.
 */
export type ProjectPromotionRecoveryDatabase = {
  database_id: string;
  name: string;
  status: 'passed' | 'missing' | 'stale' | 'pending' | 'failed' | 'unavailable' | 'blocked' | 'not_applicable' | 'unknown';
  code: string;
  needs_attention: boolean;
  latest_run_id?: string;
  last_passing_at?: string;
  action?: ManagedPostgresRecoveryAction;
  backup_check?: ManagedPostgresBackupCheck;
  bindings: Array<ProjectPromotionRecoveryBinding>;
};

