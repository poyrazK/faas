/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ManagedPostgresRecoveryAction } from './ManagedPostgresRecoveryAction.js';
import type { ProjectPromotionRecoveryBinding } from './ProjectPromotionRecoveryBinding.js';
/**
 * A bound database whose archive evidence prevents promotion.
 */
export type ProjectPromotionBackupBlocker = {
  database_id: string;
  code: string;
  status: 'missing' | 'unverified' | 'pending' | 'cleanup_pending' | 'failed' | 'unavailable' | 'stale';
  bindings: Array<ProjectPromotionRecoveryBinding>;
  action?: ManagedPostgresRecoveryAction;
};

