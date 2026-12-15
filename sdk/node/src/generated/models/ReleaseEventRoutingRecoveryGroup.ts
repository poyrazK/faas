/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRecoveryReceipt } from './ReleaseEventRecoveryReceipt.js';
import type { ReleaseEventRecoveryTarget } from './ReleaseEventRecoveryTarget.js';
/**
 * A group of related approved jobs in the incident recovery history.
 */
export type ReleaseEventRoutingRecoveryGroup = {
  target: ReleaseEventRecoveryTarget;
  receipts: Array<ReleaseEventRecoveryReceipt>;
  /**
   * Identifies the exact receipts in this group for approval.
   */
  selection: string;
};

