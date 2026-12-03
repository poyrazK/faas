/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRecoveryReceipt } from './ReleaseEventRecoveryReceipt.js';
import type { ReleaseEventRoutingReceiptRecovery } from './ReleaseEventRoutingReceiptRecovery.js';
import type { ReleaseEventRoutingRecoveryGroup } from './ReleaseEventRoutingRecoveryGroup.js';
/**
 * Retained evidence for one original receipt reviewed during routing recovery.
 */
export type ReleaseEventRoutingReceiptEvidence = {
  receipt: ReleaseEventRecoveryReceipt;
  /**
   * Current evidence status. Values include unverified, verified_delivery, eligible_for_recovery, ineligible and recovery_approved.
   */
  status: string;
  /**
   * Why the receipt is unverified. Values include routing_pending, handler_pending, history_missing, deployment_unverified and evidence_limit.
   */
  reason?: string;
  /**
   * When Gregale read this evidence.
   */
  observed_at: string;
  recovery?: ReleaseEventRoutingRecoveryGroup;
  approved_recovery?: ReleaseEventRoutingReceiptRecovery;
};

