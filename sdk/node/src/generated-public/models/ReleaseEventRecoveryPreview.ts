/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRecoveryReceipt } from './ReleaseEventRecoveryReceipt.js';
import type { ReleaseEventRecoveryTarget } from './ReleaseEventRecoveryTarget.js';
/**
 * One page of confirmed misses during a release window that ended in rollback.
 */
export type ReleaseEventRecoveryPreview = {
  deployment_id: string;
  restored_deployment_id: string;
  cutover_at: string;
  rollback_at: string;
  earliest_retained_at?: string;
  /**
   * The recorded window may include receipts outside retained history.
   */
  retention_gap: boolean;
  targets: Array<ReleaseEventRecoveryTarget>;
  subscription_id?: string;
  examined_count: number;
  skipped: Record<string, number>;
  receipts: Array<ReleaseEventRecoveryReceipt>;
  next_cursor?: string;
  /**
   * Opaque identifier for the confirmed receipts on this page.
   */
  selection?: string;
};

