/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRoutingReceiptEvidence } from './ReleaseEventRoutingReceiptEvidence.js';
import type { ReleaseEventRoutingRecoveryGroup } from './ReleaseEventRoutingRecoveryGroup.js';
/**
 * Receipts eligible for recovery after the tested subscriber route was restored.
 */
export type ReleaseEventRoutingRecoveryPreview = {
  incident_id: string;
  subscriber_app: string;
  subscriber_deployment_id: string;
  groups: Array<ReleaseEventRoutingRecoveryGroup>;
  /**
   * Fixed start of the incident window.
   */
  window_start?: string;
  /**
   * Exclusive end of the incident window.
   */
  window_end?: string;
  /**
   * Oldest acceptance boundary reached by this page.
   */
  scanned_from?: string;
  /**
   * Newest acceptance boundary for this page.
   */
  scanned_through?: string;
  /**
   * Publisher receipts evaluated on this page.
   */
  examined_count?: number;
  /**
   * Publisher receipts with unverified delivery evidence on this page.
   */
  unverified_count?: number;
  /**
   * Receipt links and reasons for the unverified outcomes on this page.
   */
  unverified_receipts?: Array<ReleaseEventRoutingReceiptEvidence>;
  /**
   * Known gaps in historical evidence such as receipt_retention or incident_start_unverified.
   */
  coverage_reasons?: Array<string>;
  /**
   * Fetch older receipts for this incident with the after query parameter.
   */
  next_cursor?: string;
  /**
   * Additional pages remain or this page encountered a historical coverage gap or an unverified outcome.
   */
  partial?: boolean;
};

