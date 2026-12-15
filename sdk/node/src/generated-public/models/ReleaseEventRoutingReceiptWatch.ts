/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRecoveryReceipt } from './ReleaseEventRecoveryReceipt.js';
/**
 * A saved watch that tracks changes to the evidence for an unresolved receipt.
 */
export type ReleaseEventRoutingReceiptWatch = {
  id: string;
  incident_id: string;
  deployment_id: string;
  receipt: ReleaseEventRecoveryReceipt;
  status: 'watching' | 'verified_delivery' | 'eligible_for_recovery' | 'receipt_expired' | 'receipt_unavailable';
  started_at: string;
  finished_at?: string;
  /**
   * Dashboard-relative path to recheck the exact watched receipt. Present for watches that became eligible for recovery.
   */
  review_url?: string;
};

